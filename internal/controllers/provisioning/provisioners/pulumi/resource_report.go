package pulumi

import (
	"fmt"
	"slices"
	"sort"
	"sync"

	fluxv2 "github.com/fluxcd/helm-controller/api/v2"
	compute "github.com/pulumi/pulumi-azure-native-sdk/compute/v3"
	azureSql "github.com/pulumi/pulumi-azure-native-sdk/sql/v3"
	"github.com/pulumi/pulumi-azure-native-sdk/storage/v3"
	"github.com/pulumi/pulumi-keycloak/sdk/v6/go/keycloak/openid"
	"github.com/pulumi/pulumi-minio/sdk/go/minio"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	mssql "github.com/pulumiverse/pulumi-mssql/sdk/go/mssql"
	"k8s.io/klog/v2"
	"totalsoft.ro/platform-controllers/internal/controllers/provisioning"
	fluxcdv2 "totalsoft.ro/platform-controllers/internal/controllers/provisioning/provisioners/pulumi/fluxcd/generated/kubernetes/helm/v2"
	fluxcdv2beta1 "totalsoft.ro/platform-controllers/internal/controllers/provisioning/provisioners/pulumi/fluxcd/generated/kubernetes/helm/v2beta1"
	provisioningv1 "totalsoft.ro/platform-controllers/pkg/apis/provisioning/v1alpha1"
)

// The details a resource report can hold. Most are named like the exported value of the same meaning.
const (
	detailFluxReleaseName   = "fluxReleaseName"
	detailNamespace         = "namespace"
	detailReleaseName       = "releaseName"
	detailChart             = "chart"
	detailVersion           = "version"
	detailChartRef          = "chartRef"
	detailDbName            = "dbName"
	detailBucketName        = "bucketName"
	detailContainerName     = "containerName"
	detailAccountName       = "accountName"
	detailClientId          = "clientId"
	detailUserPrincipalName = "userPrincipalName"
	detailVmName            = "vmName"
	detailComputerName      = "computerName"
	detailHostPoolName      = "hostPoolName"
	detailComputerNames     = "computerNames"
)

// reportedDetails lists, per kind, the only details a resource's report may hold. A detail that is not listed for the
// resource's kind is dropped, so no access key, secret key, SAS URL, client secret, password, admin user name or script
// output can end up in a report, and from there in a message. reportDetails below is what reads them.
var reportedDetails = map[provisioningv1.ProvisioningResourceKind][]string{
	provisioning.ProvisioningResourceKindHelmRelease:           {detailFluxReleaseName, detailNamespace, detailReleaseName, detailChart, detailVersion},
	provisioning.ProvisioningResourceKindHelmReleaseV2:         {detailFluxReleaseName, detailNamespace, detailReleaseName, detailChart, detailVersion, detailChartRef},
	provisioning.ProvisioningResourceKindAzureDatabase:         {detailDbName},
	provisioning.ProvisioningResourceKindAzureManagedDatabase:  {detailDbName},
	provisioning.ProvisioningResourceKindMsSqlDatabase:         {detailDbName},
	provisioning.ProvisioningResourceKindMinioBucket:           {detailBucketName},
	provisioning.ProvisioningResourceKindAzureBlobContainer:    {detailContainerName, detailAccountName},
	provisioning.ProvisioningResourceKindKeycloakClient:        {detailClientId},
	provisioning.ProvisioningResourceKindEntraUser:             {detailUserPrincipalName},
	provisioning.ProvisioningResourceKindAzureVirtualMachine:   {detailVmName, detailComputerName},
	provisioning.ProvisioningResourceKindAzureVirtualDesktop:   {detailHostPoolName, detailComputerNames},
	provisioning.ProvisioningResourceKindAzurePowerShellScript: {},
	provisioning.ProvisioningResourceKindLocalScript:           {},
}

// reportDetails registers in entry what the declared resource res became: the details of its kind, read from the
// resource its deploy function returned and from its spec. It is the only place that reads them: a detail has to be
// reachable from one of the two, so the deploy functions know nothing of the report. A value that only exists inside
// a deploy function (the public address of a virtual machine, the endpoint of a blob container's account) is not
// reported.
func reportDetails(entry *resourceReportEntry, res provisioning.ProvisioningResource, deployed pulumi.Resource) {
	switch declared := res.(type) {
	case *provisioningv1.HelmRelease:
		if release, ok := deployed.(*fluxcdv2beta1.HelmRelease); ok {
			entry.detailOutput(detailFluxReleaseName, release.Metadata.Name().Elem())
			entry.detailOutput(detailNamespace, release.Metadata.Namespace().Elem())
			entry.detailOutput(detailReleaseName, release.Spec.ReleaseName().Elem())
		}
		entry.detail(detailChart, declared.Spec.Release.Chart.Spec.Chart)
		entry.detail(detailVersion, declared.Spec.Release.Chart.Spec.Version)

	case *provisioningv1.HelmReleaseV2:
		if release, ok := deployed.(*fluxcdv2.HelmRelease); ok {
			entry.detailOutput(detailFluxReleaseName, release.Metadata.Name().Elem())
			entry.detailOutput(detailNamespace, release.Metadata.Namespace().Elem())
			entry.detailOutput(detailReleaseName, release.Spec.ReleaseName().Elem())
		}
		if chart := declared.Spec.Release.Chart; chart != nil {
			entry.detail(detailChart, chart.Spec.Chart)
			entry.detail(detailVersion, chart.Spec.Version)
		} else if chartRef := declared.Spec.Release.ChartRef; chartRef != nil {
			entry.detail(detailChartRef, helmChartRefDetail(chartRef))
		}

	case *provisioningv1.AzureDatabase:
		if db, ok := deployed.(*azureSql.Database); ok {
			entry.detailOutput(detailDbName, db.Name)
		}

	case *provisioningv1.AzureManagedDatabase:
		if db, ok := deployed.(*azureSql.ManagedDatabase); ok {
			entry.detailOutput(detailDbName, db.Name)
		}

	case *provisioningv1.MsSqlDatabase:
		if db, ok := deployed.(*mssql.Database); ok {
			entry.detailOutput(detailDbName, db.Name)
		}

	case *provisioningv1.MinioBucket:
		if bucket, ok := deployed.(*minio.S3Bucket); ok {
			entry.detailOutput(detailBucketName, bucket.Bucket)
		}

	case *provisioningv1.AzureBlobContainer:
		if container, ok := deployed.(*storage.BlobContainer); ok {
			entry.detailOutput(detailContainerName, container.Name)
		}
		entry.detail(detailAccountName, declared.Spec.StorageAccount.AccountName)

	case *provisioningv1.KeycloakClient:
		if client, ok := deployed.(*openid.Client); ok {
			entry.detailOutput(detailClientId, client.ClientId)
		}

	case *provisioningv1.EntraUser:
		entry.detail(detailUserPrincipalName, declared.Spec.UserPrincipalName)

	case *provisioningv1.AzureVirtualMachine:
		if vm, ok := deployed.(*compute.VirtualMachine); ok {
			entry.detailOutput(detailVmName, vm.Name)
			entry.detailOutput(detailComputerName, vm.OsProfile.ComputerName().Elem())
		}

	case *provisioningv1.AzureVirtualDesktop:
		if avd, ok := deployed.(*AzureVirtualDesktop); ok {
			entry.detailOutput(detailHostPoolName, avd.HostPool.Name)
			if len(avd.VMs) > 0 {
				entry.detailOutput(detailComputerNames, joinProp(avd.VMs, func(vm *AzureVirtualDesktopVM) pulumi.StringOutput { return vm.ComputerName }))
			}
		}

	case *provisioningv1.AzurePowerShellScript, *provisioningv1.LocalScript:
		// the entry alone: what a script prints is exported, never reported
	}
}

// helmChartRefDetail names the chart a release references, for its resource report: "<kind>/<namespace>/<name>",
// without the namespace when the reference has none.
func helmChartRefDetail(chartRef *fluxv2.CrossNamespaceSourceReference) string {
	if chartRef.Namespace == "" {
		return fmt.Sprintf("%s/%s", chartRef.Kind, chartRef.Name)
	}
	return fmt.Sprintf("%s/%s/%s", chartRef.Kind, chartRef.Namespace, chartRef.Name)
}

// resourceReport collects, while a stack's program runs, what each declared provisioning resource becomes for the
// target: the Resources of the provisioning result. It is filled in process, from values the program already has:
// nothing is added to the stack's outputs or state, so reporting never makes an unchanged stack report a change.
type resourceReport struct {
	mu      sync.Mutex
	entries map[provisioning.DeclaredResource]*provisioning.ProvisionedResource
}

// newResourceReport returns an empty report.
func newResourceReport() *resourceReport {
	return &resourceReport{
		entries: map[provisioning.DeclaredResource]*provisioning.ProvisionedResource{},
	}
}

// resourceReportEntry is the report of one declared resource, which reportDetails registers its details in.
type resourceReportEntry struct {
	report *resourceReport
	key    provisioning.DeclaredResource
}

// forResource starts the report entry of res, of the given kind, and returns it. imports are the resource's own
// import options (see importOptions.forResource). The entry replaces the one of an earlier run of the stack's program
// (see updateStack). Safe to call on a nil receiver, which returns a nil entry.
func (r *resourceReport) forResource(kind string, res provisioning.ProvisioningResource, imports *importOptions) *resourceReportEntry {
	if r == nil {
		return nil
	}

	key := provisioning.DeclaredResource{Kind: kind, Name: res.GetName(), Namespace: res.GetNamespace()}
	entry := &provisioning.ProvisionedResource{
		Kind:      key.Kind,
		Name:      key.Name,
		Namespace: key.Namespace,
		Details:   map[string]string{},
	}
	if honorsImport(provisioningv1.ProvisioningResourceKind(kind)) {
		importing := imports != nil && imports.enabled
		entry.Import = &importing
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[key] = entry
	return &resourceReportEntry{report: r, key: key}
}

// detail registers a detail of the resource. An empty value is left out, and so is a detail that reportedDetails does
// not list for the resource's kind. Safe to call on a nil receiver.
func (e *resourceReportEntry) detail(name, value string) {
	if e == nil || value == "" {
		return
	}
	if !slices.Contains(reportedDetails[provisioningv1.ProvisioningResourceKind(e.key.Kind)], name) {
		klog.ErrorS(nil, "Dropping a resource detail that is not reported for its kind", "kind", e.key.Kind, "detail", name)
		return
	}

	e.report.mu.Lock()
	defer e.report.mu.Unlock()
	e.report.entries[e.key].Details[name] = value
}

// detailOutput registers a detail whose value is an output of the stack's program, once it resolves. The program only
// ends after its outputs resolve, so the detail is there when the update returns; a value that stays unknown, as in a
// preview, is left out. Safe to call on a nil receiver.
func (e *resourceReportEntry) detailOutput(name string, value pulumi.StringInput) {
	if e == nil {
		return
	}
	if plain, ok := value.(pulumi.String); ok {
		// A plain value becomes an output the program doesn't wait for.
		e.detail(name, string(plain))
		return
	}
	value.ToStringOutput().ApplyT(func(resolved string) string {
		e.detail(name, resolved)
		return resolved
	})
}

// resources returns the report's entries, ordered by kind, namespace and name.
func (r *resourceReport) resources() []provisioning.ProvisionedResource {
	r.mu.Lock()
	defer r.mu.Unlock()

	keys := make([]provisioning.DeclaredResource, 0, len(r.entries))
	for key := range r.entries {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Before(keys[j]) })

	resources := make([]provisioning.ProvisionedResource, 0, len(keys))
	for _, key := range keys {
		resources = append(resources, *r.entries[key])
	}
	return resources
}
