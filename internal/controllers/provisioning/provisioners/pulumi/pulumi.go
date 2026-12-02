// https://github.com/pulumi/pulumi/tree/master/sdk/go/auto

package pulumi

import (
	"context"
	"fmt"
	"reflect"

	"github.com/pulumi/pulumi/sdk/v3/go/common/apitype"

	"os"

	"strconv"

	"github.com/pulumi/pulumi/sdk/v3/go/auto"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optdestroy"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/opthistory"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"k8s.io/klog/v2"
	"totalsoft.ro/platform-controllers/internal/controllers/provisioning"
	platformv1 "totalsoft.ro/platform-controllers/pkg/apis/platform/v1alpha1"
	provisioningv1 "totalsoft.ro/platform-controllers/pkg/apis/provisioning/v1alpha1"
)

var (
	EnvPulumiSkipRefresh        = "PULUMI_SKIP_REFRESH"
	EnvAzureEnabled             = "AZURE_ENABLED"
	EnvAzureUseWorkloadIdentity = "AZURE_USE_WORKLOAD_IDENTITY"
	EnvAzureAksOidcIssuerUrl    = "AZURE_AKS_OIDC_ISSUER_URL"
)

type provisionedResourceMap = map[provisioningv1.ProvisioningResourceIdendtifier]pulumi.Resource

// Provisioner runs the domain stacks with the Pulumi Automation API, against the backend and with the credentials
// the environment configures.
type Provisioner struct{}

var _ provisioning.Provisioner = Provisioner{}

// Provision updates the stack of domain for target to the resources in infra, or destroys and removes the stack when
// infra has none.
func (Provisioner) Provision(target provisioning.ProvisioningTarget, domain string, infra *provisioning.InfrastructureManifests) provisioning.ProvisioningResult {
	result := provisioning.ProvisioningResult{}
	upRes := auto.UpResult{}
	destroyRes := auto.DestroyResult{}
	emptyDeployFunc := func(ctx *pulumi.Context) error { return nil }

	anyAzureDb := len(infra.AzureDbs) > 0
	anyManagedAzureDb := len(infra.AzureManagedDbs) > 0
	anyAzurePowerShellScript := len(infra.AzurePowerShellScripts) > 0
	anyHelmRelease := len(infra.HelmReleases) > 0
	anyHelmReleaseV2 := len(infra.HelmReleaseV2s) > 0
	anyVirtualMachine := len(infra.AzureVirtualMachines) > 0
	anyVirtualDesktop := len(infra.AzureVirtualDesktops) > 0
	anyEntraUser := len(infra.EntraUsers) > 0
	anyMinioBucket := len(infra.MinioBuckets) > 0
	anyAzureBlobContainer := len(infra.AzureBlobContainers) > 0
	anyKeycloakClient := len(infra.KeycloakClients) > 0
	anyMssqlDb := len(infra.MsSqlDbs) > 0
	anyLocalScript := len(infra.LocalScripts) > 0

	anyResource := anyAzureDb || anyManagedAzureDb || anyHelmRelease || anyHelmReleaseV2 || anyVirtualMachine ||
		anyVirtualDesktop || anyEntraUser || anyAzurePowerShellScript || anyMssqlDb || anyMinioBucket || anyAzureBlobContainer || anyKeycloakClient || anyLocalScript
	needsResourceGroup := anyVirtualMachine || anyVirtualDesktop || anyAzurePowerShellScript

	stackName := stackNameFor(target, domain)

	if anyResource {
		// The minio provider's bucket refresh treats an unreachable server as a deleted bucket and drops
		// it from the stack state (pulumi-minio is stuck on terraform-provider-minio v1.20.1, which lacks
		// the upstream fix), so don't let the refresh run while a MinIO server is down.
		if anyMinioBucket {
			if result.Error = checkMinioReachable(context.Background(), infra.MinioBuckets); result.Error != nil {
				return result
			}
		}
		imports := newImportOptions(target, infra)
		report := newResourceReport()
		upRes, result.Error = updateStack(stackName, target.GetPlatformName(), imports, infra.SecretStore, deployFunc(target, domain, infra, needsResourceGroup, imports, report))
		if result.Error != nil {
			return result
		}
		result.Changes = changesOf(upRes.Summary)
		result.Resources = report.resources()
	} else {
		destroyRes, result.Error = tryDestroyAndDeleteStack(stackName, target.GetPlatformName(), emptyDeployFunc)
		if result.Error != nil {
			return result
		}
		result.Changes = changesOf(destroyRes.Summary)
	}

	return result
}

func stackNameFor(target provisioning.ProvisioningTarget, domain string) string {
	return provisioning.MatchTarget(target,
		func(tenant *platformv1.Tenant) string {
			return fmt.Sprintf("%s-%s", tenant.GetName(), domain)
		},
		func(*platformv1.Platform) string {
			return fmt.Sprintf("platform-%s", domain)
		},
	)
}

// IsProvisioned tells whether the target's stack for domain has had at least one successful update. A stack that
// doesn't exist (never provisioned, or destroyed because the domain has no resources left) has not.
func (Provisioner) IsProvisioned(target provisioning.ProvisioningTarget, domain string) (bool, error) {
	ctx := context.Background()
	stackName := stackNameFor(target, domain)
	emptyDeployFunc := func(ctx *pulumi.Context) error { return nil }

	s, err := auto.SelectStackInlineSource(ctx, stackName, target.GetPlatformName(), emptyDeployFunc)
	if err != nil {
		if auto.IsSelectStack404Error(err) {
			return false, nil
		}
		return false, fmt.Errorf("failed to select stack %s: %w", stackName, err)
	}

	history, err := s.History(ctx, 0, 0, opthistory.ShowSecrets(false))
	if err != nil {
		return false, fmt.Errorf("failed to read the history of stack %s: %w", stackName, err)
	}

	return hasSucceededUpdate(history), nil
}

func hasSucceededUpdate(history []auto.UpdateSummary) bool {
	for _, update := range history {
		if update.Kind == string(apitype.UpdateUpdate) && update.Result == string(apitype.SucceededResult) {
			return true
		}
	}
	return false
}

// changesOf turns the resource changes of a stack update or destroy into the controller's change counts. The counts
// are of the stack's resources: every resource the domain's program registers, and the stack itself.
//
// Pulumi counts by operation. Each operation the controller has a word for goes to its count. Any other operation
// (reading an external resource, for one) counts as Updated: it is not "same", so it must show as a change, the way
// every operation other than "same" has always made the provisioner report changes and start the migrations.
func changesOf(summary auto.UpdateSummary) provisioning.ProvisioningChanges {
	changes := provisioning.ProvisioningChanges{}
	if summary.ResourceChanges == nil {
		return changes
	}
	for op, count := range *summary.ResourceChanges {
		switch apitype.OpType(op) {
		case apitype.OpSame:
			changes.Unchanged += count
		case apitype.OpCreate:
			changes.Created += count
		case apitype.OpImport:
			changes.Imported += count
		case apitype.OpUpdate:
			changes.Updated += count
		case apitype.OpReplace:
			changes.Replaced += count
		case apitype.OpDelete:
			changes.Deleted += count
		default:
			changes.Updated += count
		}
	}
	return changes
}

func updateStack(stackName, projectName string, imports *importOptions, secretStore *provisioning.SecretStore, deployFunc pulumi.RunFunc) (auto.UpResult, error) {
	ctx := context.Background()

	s, err := createOrSelectStack(ctx, stackName, projectName, secretStore, deployFunc)
	if err != nil {
		klog.ErrorS(err, "Failed to create or select stack", "name", stackName)
		return auto.UpResult{}, err
	}

	// deployFunc reads imports only once Up runs it, so loading the managed set here is in time.
	if err := imports.loadManagedResources(ctx, s); err != nil {
		klog.ErrorS(err, "Failed to load managed resources", "name", stackName)
		return auto.UpResult{}, err
	}
	klog.V(4).InfoS("Starting stack update", "name", stackName)

	// wire up our update to stream progress to stdout
	stdoutStreamer := optup.ProgressStreams(os.Stdout)
	res, err := s.Up(ctx, stdoutStreamer)
	if err != nil {
		klog.ErrorS(err, "Failed to update stack", "name", stackName)
		return auto.UpResult{}, err
	}
	klog.V(4).InfoS("Stack update succeeded!", "name", stackName)
	klog.V(4).InfoS("Stack results", "name", stackName, "Outputs", res.Outputs)

	if imports.needsPostImportUpdate() {
		// The imported resources are managed now, so this second update no longer ignores the inputs
		// that were allowed to drift while importing them (see importResource) and converges them.
		if err := imports.loadManagedResources(ctx, s); err != nil {
			klog.ErrorS(err, "Failed to load managed resources", "name", stackName)
			return auto.UpResult{}, err
		}
		klog.V(4).InfoS("Starting post-import stack update", "name", stackName)
		if _, err := s.Up(ctx, stdoutStreamer); err != nil {
			klog.ErrorS(err, "Failed post-import stack update", "name", stackName)
			return auto.UpResult{}, err
		}
		klog.V(4).InfoS("Post-import stack update succeeded!", "name", stackName)
	}

	// The first update's summary is the one that reports the imports as changes.
	return res, err
}

func tryDestroyAndDeleteStack(stackName, projectName string, deployFunc pulumi.RunFunc) (auto.DestroyResult, error) {
	ctx := context.Background()
	s, err := auto.SelectStackInlineSource(ctx, stackName, projectName, deployFunc)
	if err != nil {
		// ignore if stack is not found
		if auto.IsSelectStack404Error(err) {
			klog.V(4).Info("Skipping destroy because stack was not found")
			return auto.DestroyResult{}, nil
		}
		klog.Errorf("Failed to select stack: %v", err)
		return auto.DestroyResult{}, err
	}
	klog.V(4).Info("Starting destroy")
	// wire up our update to stream progress to stdout
	stdoutStreamer := optdestroy.ProgressStreams(os.Stdout)
	res, err := s.Destroy(ctx, stdoutStreamer)
	if err != nil {
		klog.Errorf("Failed to destroy stack: %v", err)
		return auto.DestroyResult{}, err
	}

	klog.V(4).Info("Destroy succeeded!")

	klog.V(4).Info("Starting remove")
	// wire up our update to stream progress to stdout
	err = s.Workspace().RemoveStack(ctx, stackName)
	if err != nil {
		klog.Errorf("Failed to remove stack: %v", err)
		return res, err
	}
	klog.V(4).Info("Remove stack succeeded!")

	return res, nil
}

// createOrSelectStack creates the stack or selects the existing one, installs the plugins, and sets the stack
// configuration: the providers' settings, and the platform's secret store that toVault exports are written to.
func createOrSelectStack(ctx context.Context, stackName, projectName string, secretStore *provisioning.SecretStore, deployFunc pulumi.RunFunc) (auto.Stack, error) {
	s, err := auto.UpsertStackInlineSource(ctx, stackName, projectName, deployFunc)
	//auto.EnvVars(map[string]string{})
	if err != nil {
		klog.Errorf("Failed to create or select stack: %v", err)
		return auto.Stack{}, err
	}

	klog.V(4).Info("Installing plugins")
	w := s.Workspace()

	azureEnabled, err := strconv.ParseBool(os.Getenv(EnvAzureEnabled))
	if err != nil {
		klog.Errorf("Failed to parse %s: %v", EnvAzureEnabled, err)
		return auto.Stack{}, err
	}

	// for inline source programs, we must manage plugins ourselves
	if azureEnabled {
		err = w.InstallPlugin(ctx, "azure-native", "v3.32.0")
		if err != nil {
			klog.Errorf("Failed to install azure-native plugin: %v", err)
			return auto.Stack{}, err
		}
		err = w.InstallPlugin(ctx, "azuread", "v5.53.8")
		if err != nil {
			klog.Errorf("Failed to install azure-ad plugin: %v", err)
			return auto.Stack{}, err
		}
	}
	err = w.InstallPlugin(ctx, "random", "v4.19.2")
	if err != nil {
		klog.Errorf("Failed to install random plugin: %v", err)
		return auto.Stack{}, err
	}
	err = w.InstallPlugin(ctx, "vault", "v5.20.0")
	if err != nil {
		klog.Errorf("Failed to install vault plugin: %v", err)
		return auto.Stack{}, err
	}
	err = w.InstallPlugin(ctx, "kubernetes", "v4.30.0")
	if err != nil {
		klog.Errorf("Failed to install kubernetes plugin: %v", err)
		return auto.Stack{}, err
	}
	err = w.InstallPlugin(ctx, "mssql", "v0.1.0")
	if err != nil {
		klog.Errorf("Failed to install mssql plugin: %v", err)
		return auto.Stack{}, err
	}
	err = w.InstallPlugin(ctx, "command", "v1.2.1")
	if err != nil {
		klog.Errorf("Failed to install command plugin: %v", err)
		return auto.Stack{}, err
	}
	err = w.InstallPlugin(ctx, "minio", "v0.16.9")
	if err != nil {
		klog.Errorf("Failed to install minio plugin: %v", err)
		return auto.Stack{}, err
	}
	err = w.InstallPlugin(ctx, "keycloak", "v6.15.0")
	if err != nil {
		klog.Errorf("Failed to install keycloak plugin: %v", err)
		return auto.Stack{}, err
	}
	klog.V(4).Info("Successfully installed plugins")

	// set stack configuration
	configValues := map[string]auto.ConfigValue{}

	if os.Getenv("MINIO_ENDPOINT") != "" {
		configValues["minio:minioServer"] = auto.ConfigValue{Value: os.Getenv("MINIO_ENDPOINT")}
	}
	if os.Getenv("MINIO_ACCESS_KEY") != "" {
		configValues["minio:minio_user"] = auto.ConfigValue{Value: os.Getenv("MINIO_ACCESS_KEY")}
	}
	if os.Getenv("MINIO_SECRET_KEY") != "" {
		configValues["minio:minio_password"] = auto.ConfigValue{Value: os.Getenv("MINIO_SECRET_KEY"), Secret: true}
	}

	if azureEnabled {
		useWorkloadIdentity, err := strconv.ParseBool(os.Getenv(EnvAzureUseWorkloadIdentity))
		if err != nil {
			return auto.Stack{}, fmt.Errorf("invalid value for %s: %w", EnvAzureUseWorkloadIdentity, err)
		}

		azureConfigValues := map[string]auto.ConfigValue{
			"azure-native:location":       {Value: os.Getenv("AZURE_LOCATION")},
			"azure-native:subscriptionId": {Value: os.Getenv("AZURE_SUBSCRIPTION_ID")},
			"azure-native:tenantId":       {Value: os.Getenv("AZURE_TENANT_ID")},
			"azuread:tenantId":            {Value: os.Getenv("ARM_TENANT_ID")},
		}

		if useWorkloadIdentity {
			clientId := os.Getenv("AZURE_CLIENT_ID")
			if clientId == "" {
				return auto.Stack{}, fmt.Errorf("MSI is enabled but AZURE_CLIENT_ID is not set; ensure Workload Identity is configured correctly")
			}
			tokenFile := os.Getenv("AZURE_FEDERATED_TOKEN_FILE")
			if tokenFile == "" {
				return auto.Stack{}, fmt.Errorf("MSI is enabled but AZURE_FEDERATED_TOKEN_FILE is not set; ensure the Workload Identity webhook is active")
			}
			azureConfigValues["azure-native:useOidc"] = auto.ConfigValue{Value: "true"}
			azureConfigValues["azure-native:oidcTokenFilePath"] = auto.ConfigValue{Value: tokenFile}
			azureConfigValues["azure-native:clientId"] = auto.ConfigValue{Value: clientId}
			azureConfigValues["azuread:useOidc"] = auto.ConfigValue{Value: "true"}
			azureConfigValues["azuread:oidcTokenFilePath"] = auto.ConfigValue{Value: tokenFile}
			azureConfigValues["azuread:clientId"] = auto.ConfigValue{Value: clientId}
		} else {
			azureConfigValues["azure-native:clientId"] = auto.ConfigValue{Value: os.Getenv("AZURE_CLIENT_ID")}
			azureConfigValues["azure-native:clientSecret"] = auto.ConfigValue{Value: os.Getenv("AZURE_CLIENT_SECRET"), Secret: true}
			azureConfigValues["azuread:clientId"] = auto.ConfigValue{Value: os.Getenv("ARM_CLIENT_ID")}
			azureConfigValues["azuread:clientSecret"] = auto.ConfigValue{Value: os.Getenv("ARM_CLIENT_SECRET"), Secret: true}
		}

		for key, value := range azureConfigValues {
			configValues[key] = value
		}
	}

	for key, value := range secretStoreConfig(projectName, azureEnabled, secretStore) {
		configValues[key] = value
	}

	if len(configValues) > 0 {
		err := s.SetAllConfig(ctx, configValues)
		if err != nil {
			klog.Errorf("Failed to set config: %v", err)
			return auto.Stack{}, err
		} else {
			klog.V(4).Info("Successfully set config")
		}
	}

	if skipRefresh, err := strconv.ParseBool(os.Getenv(EnvPulumiSkipRefresh)); err == nil && skipRefresh {
		klog.V(4).Info("Skipping refresh")
	} else {
		klog.V(4).Info("Starting refresh")
		_, err = s.Refresh(ctx)
		if err != nil {
			klog.Errorf("Failed to refresh stack: %v", err)
			return auto.Stack{}, err
		}

		klog.V(4).Info("Refresh succeeded!")
	}

	return s, nil
}

func deployResource(target provisioning.ProvisioningTarget,
	rgName *pulumi.StringOutput,
	res provisioning.ProvisioningResource,
	dependencies []pulumi.Resource,
	imports *importOptions,
	report *resourceReport,
	ctx *pulumi.Context) (deployed pulumi.Resource, err error) {

	kind := res.GetObjectKind().GroupVersionKind().Kind
	imports = imports.forResource(res.GetProvisioningMeta())

	// https://github.com/kubernetes/client-go/issues/308
	if kind == "" {
		kind = reflect.Indirect(reflect.ValueOf(res)).Type().Name()
	}

	// What the resource became is read from what its deploy function returns, once it has returned without an error.
	entry := report.forResource(kind, res, imports)
	defer func() {
		if err == nil {
			reportDetails(entry, res, deployed)
		}
	}()

	switch kind {
	case string(provisioning.ProvisioningResourceKindKeycloakClient):
		return deployKeycloakClient(target, res.(*provisioningv1.KeycloakClient), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindMinioBucket):
		return deployMinioBucket(target, res.(*provisioningv1.MinioBucket), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindAzureBlobContainer):
		return deployAzureBlobContainer(target, res.(*provisioningv1.AzureBlobContainer), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindEntraUser):
		return deployEntraUser(target, res.(*provisioningv1.EntraUser), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindAzureDatabase):
		return deployAzureDb(target, res.(*provisioningv1.AzureDatabase), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindAzureManagedDatabase):
		return deployAzureManagedDb(target, res.(*provisioningv1.AzureManagedDatabase), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindAzurePowerShellScript):
		return deployAzurePowerShellScript(target, *rgName, res.(*provisioningv1.AzurePowerShellScript), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindHelmRelease):
		return deployHelmRelease(target, res.(*provisioningv1.HelmRelease), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindHelmReleaseV2):
		return deployHelmReleaseV2(target, res.(*provisioningv1.HelmReleaseV2), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindAzureVirtualMachine):
		return deployAzureVirtualMachine(target, *rgName, res.(*provisioningv1.AzureVirtualMachine), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindAzureVirtualDesktop):
		return deployAzureVirtualDesktop(target, *rgName, res.(*provisioningv1.AzureVirtualDesktop), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindMsSqlDatabase):
		return deployMsSqlDb(target, res.(*provisioningv1.MsSqlDatabase), dependencies, imports, ctx)
	case string(provisioning.ProvisioningResourceKindLocalScript):
		return deployLocalScript(target, res.(*provisioningv1.LocalScript), dependencies, imports, ctx)
	default:
		return nil, fmt.Errorf("unknown resource kind: %s", kind)
	}
}

func deployResourceWithDeps(target provisioning.ProvisioningTarget, rgName *pulumi.StringOutput, res provisioning.ProvisioningResource, provisionedRes provisionedResourceMap, infra *provisioning.InfrastructureManifests, imports *importOptions, report *resourceReport, ctx *pulumi.Context) (pulumi.Resource, error) {

	id := provisioningv1.ProvisioningResourceIdendtifier{Name: res.GetName(), Kind: provisioningv1.ProvisioningResourceKind(res.GetObjectKind().GroupVersionKind().Kind)}
	if pulumiRes, found := provisionedRes[id]; found {
		return pulumiRes, nil
	}

	pulumiDeps := []pulumi.Resource{}

	for _, dep := range res.GetProvisioningMeta().DependsOn {
		if provRes, found := infra.Get(dep); found {
			pulumiRes, err := deployResourceWithDeps(target, rgName, provRes, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return nil, err
			}
			pulumiDeps = append(pulumiDeps, pulumiRes)
		}
	}

	pulumiRes, err := deployResource(target, rgName, res, pulumiDeps, imports, report, ctx)
	if err != nil {
		return nil, err
	}

	provisionedRes[id] = pulumiRes

	return pulumiRes, nil
}

func deployFunc(target provisioning.ProvisioningTarget, domain string,
	infra *provisioning.InfrastructureManifests, needsResourceGroup bool, imports *importOptions, report *resourceReport) pulumi.RunFunc {

	return func(ctx *pulumi.Context) error {

		provisionedRes := make(provisionedResourceMap)

		var rgName *pulumi.StringOutput

		if needsResourceGroup {
			resGroupName, err := deployAzureRG(target, domain, imports)(ctx)
			if err != nil {
				return err
			}

			rgName = &resGroupName
		}

		for _, user := range infra.EntraUsers {
			_, err := deployResourceWithDeps(target, rgName, user, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, user := range infra.MinioBuckets {
			_, err := deployResourceWithDeps(target, rgName, user, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, container := range infra.AzureBlobContainers {
			_, err := deployResourceWithDeps(target, rgName, container, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, keycloakClient := range infra.KeycloakClients {
			_, err := deployResourceWithDeps(target, rgName, keycloakClient, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, db := range infra.AzureDbs {
			_, err := deployResourceWithDeps(target, rgName, db, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, db := range infra.AzureManagedDbs {
			_, err := deployResourceWithDeps(target, rgName, db, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, db := range infra.AzurePowerShellScripts {
			_, err := deployResourceWithDeps(target, rgName, db, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, hr := range infra.HelmReleases {
			_, err := deployResourceWithDeps(target, rgName, hr, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, hrV2 := range infra.HelmReleaseV2s {
			_, err := deployResourceWithDeps(target, rgName, hrV2, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, vm := range infra.AzureVirtualMachines {
			_, err := deployResourceWithDeps(target, rgName, vm, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, avd := range infra.AzureVirtualDesktops {
			_, err := deployResourceWithDeps(target, rgName, avd, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, db := range infra.MsSqlDbs {
			_, err := deployResourceWithDeps(target, rgName, db, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		for _, ls := range infra.LocalScripts {
			_, err := deployResourceWithDeps(target, rgName, ls, provisionedRes, infra, imports, report, ctx)
			if err != nil {
				return err
			}
		}

		return nil
	}
}
