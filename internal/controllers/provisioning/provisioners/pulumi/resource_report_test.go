package pulumi

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	fluxv2 "github.com/fluxcd/helm-controller/api/v2"
	"github.com/pulumi/pulumi/sdk/v3/go/auto"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"totalsoft.ro/platform-controllers/internal/controllers/provisioning"
	provisioningv1 "totalsoft.ro/platform-controllers/pkg/apis/provisioning/v1alpha1"
)

// The secret values the mocked providers return, which no report may hold.
const (
	testRandomPassword     = "Test-Password-123!"
	testMinioAccessKey     = "minio-access-key-value"
	testMinioSecretKey     = "minio-secret-key-value"
	testClientSecret       = "keycloak-client-secret-value"
	testScriptOutput       = "script-output-value"
	testAzureNameSuffix    = "a1b2c3d4"
	testSasSignatureMarker = "sig="
)

// reportMocks answers like the resourceCaptureMocks it wraps, and adds the provider-computed outputs the reported
// details are read from, together with the secrets the same resources return.
type reportMocks struct {
	*resourceCaptureMocks
}

func newReportMocks() reportMocks {
	return reportMocks{newResourceCaptureMocks()}
}

func (m reportMocks) NewResource(args pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	id, outputs, err := m.resourceCaptureMocks.NewResource(args)

	switch args.TypeToken {
	case azureSqlDatabaseType, azureSqlManagedDatabaseType, "azure-native:desktopvirtualization:HostPool":
		// azure-native names a resource that is given no name after its logical name, with a random suffix.
		outputs["name"] = resource.NewStringProperty(args.Name + testAzureNameSuffix)
	case "azure-native:compute:VirtualMachine":
		outputs["name"] = args.Inputs["vmName"]
	case azureBlobContainerType:
		// ARM returns the container's name as the resource's name
		outputs["name"] = args.Inputs["containerName"]
	case "minio:index/iamServiceAccount:IamServiceAccount":
		outputs["accessKey"] = resource.NewStringProperty(testMinioAccessKey)
		outputs["secretKey"] = resource.NewStringProperty(testMinioSecretKey)
	case "keycloak:openid/client:Client":
		outputs["clientSecret"] = resource.NewStringProperty(testClientSecret)
	case "command:local:Command":
		outputs["stdout"] = resource.NewStringProperty(testScriptOutput)
	case "azure-native:resources:AzurePowerShellScript":
		outputs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{
			"result": resource.NewStringProperty(testScriptOutput),
		})
	}
	return id, outputs, err
}

// reportOf deploys res for tenant1 of platform dev in a mocked program, the way a stack's program does, and returns
// the resource's report.
func reportOf(t *testing.T, monitor pulumi.MockResourceMonitor, res provisioning.ProvisioningResource,
	imports *importOptions) provisioning.ProvisionedResource {
	t.Helper()

	tenant := newTenant("tenant1", "dev")
	report := newResourceReport()
	err := pulumi.RunErr(func(ctx *pulumi.Context) error {
		rgName := pulumi.String("my-rg").ToStringOutput()
		_, err := deployResource(tenant, &rgName, res, []pulumi.Resource{}, imports, report, ctx)
		return err
	}, pulumi.WithMocks("project", "stack", monitor))
	require.NoError(t, err)

	resources := report.resources()
	require.Len(t, resources, 1)
	return resources[0]
}

// assertNoSecrets checks that none of the secrets is anywhere in the reported resource, as it is published.
func assertNoSecrets(t *testing.T, reported provisioning.ProvisionedResource, secrets ...string) {
	t.Helper()
	published, err := json.Marshal(reported)
	require.NoError(t, err)
	for _, secret := range secrets {
		assert.NotContains(t, string(published), secret)
	}
}

// registeredValues returns every string the mocked providers were given or returned for the registered resources, to
// check that a secret a test looks for was really there to leak.
func (m reportMocks) registeredValues(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	var all strings.Builder
	// by type, not by name: a ConfigMap and a Secret exported for the same object share their name
	for _, resources := range m.byType {
		for _, args := range resources {
			inputs, err := json.Marshal(args.Inputs.Mappable())
			require.NoError(t, err)
			all.Write(inputs)
		}
	}
	return all.String()
}

func boolPtr(b bool) *bool { return &b }

func TestResourceReportHelmRelease(t *testing.T) {
	reported := reportOf(t, newReportMocks(), newHr("my-helm-release", "dev"), nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "HelmRelease",
		Name:      "my-helm-release",
		Namespace: metav1.NamespaceDefault,
		Details: map[string]string{
			"fluxReleaseName": "my-helm-release-tenant1",
			"namespace":       metav1.NamespaceDefault,
			"releaseName":     "my-helm-release-tenant1",
			"chart":           "my-chart",
			"version":         "1.0.0",
		},
	}, reported)
	assert.Nil(t, reported.Import, "a Helm release doesn't honor import")
}

func TestResourceReportHelmReleaseV2(t *testing.T) {
	t.Run("with a chart", func(t *testing.T) {
		hr := newHrV2("my-helm-release-v2", "dev")
		hr.Namespace = "qa-hcm"
		hr.Spec.Release.ReleaseName = "charisma-online"

		reported := reportOf(t, newReportMocks(), hr, nil)

		assert.Equal(t, provisioning.ProvisionedResource{
			Kind:      "HelmReleaseV2",
			Name:      "my-helm-release-v2",
			Namespace: "qa-hcm",
			Details: map[string]string{
				"fluxReleaseName": "my-helm-release-v2-tenant1",
				"namespace":       "qa-hcm",
				"releaseName":     "charisma-online-tenant1",
				"chart":           "my-chart",
				"version":         "1.0.0",
			},
		}, reported)
	})

	t.Run("with a chart reference", func(t *testing.T) {
		hr := newHrV2("my-helm-release-v2", "dev")
		hr.Spec.Release.Chart = nil
		hr.Spec.Release.ChartRef = &fluxv2.CrossNamespaceSourceReference{Kind: "OCIRepository", Name: "my-chart", Namespace: "flux-system"}

		reported := reportOf(t, newReportMocks(), hr, nil)

		assert.Equal(t, map[string]string{
			"fluxReleaseName": "my-helm-release-v2-tenant1",
			"namespace":       metav1.NamespaceDefault,
			"releaseName":     "my-helm-release-tenant1",
			"chartRef":        "OCIRepository/flux-system/my-chart",
		}, reported.Details)
	})

	t.Run("with a chart reference in the release's namespace", func(t *testing.T) {
		assert.Equal(t, "OCIRepository/my-chart",
			helmChartRefDetail(&fluxv2.CrossNamespaceSourceReference{Kind: "OCIRepository", Name: "my-chart"}))
	})

	t.Run("without a version", func(t *testing.T) {
		hr := newHrV2("my-helm-release-v2", "dev")
		hr.Spec.Release.Chart.Spec.Version = ""

		reported := reportOf(t, newReportMocks(), hr, nil)

		assert.NotContains(t, reported.Details, "version", "an empty detail is left out")
		assert.Equal(t, "my-chart", reported.Details["chart"])
	})
}

func TestResourceReportAzureDatabase(t *testing.T) {
	setAzureMssqlAuthEnv(t)
	azureDb := newAzureDb("my-azure-db")
	azureDb.Namespace = "qa"
	azureDb.Spec.Users = []provisioningv1.DatabaseUserSpec{{Name: "app", Roles: []string{"db_owner"}}}
	monitor := newReportMocks()

	reported := reportOf(t, monitor, azureDb, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "AzureDatabase",
		Name:      "my-azure-db",
		Namespace: "qa",
		// the name Azure reports, not the one the provisioner asked for
		Details: map[string]string{"dbName": "my-azure-db_dev_tenant1" + testAzureNameSuffix},
		Import:  boolPtr(false),
	}, reported)
	assert.Contains(t, monitor.registeredValues(t), testRandomPassword, "the user's password was generated")
	assertNoSecrets(t, reported, testRandomPassword, "test-client-secret")
}

func TestResourceReportAzureManagedDatabase(t *testing.T) {
	setAzureMssqlAuthEnv(t)
	azureDb := newAzureManagedDb("my-mi-db")
	azureDb.Spec.Users = []provisioningv1.DatabaseUserSpec{{Name: "app", Roles: []string{"db_owner"}}}
	azureDb.Spec.RestoreFrom = provisioningv1.AzureManagedDatabaseRestoreSpec{
		BackupFileName:   "backup.bak",
		StorageContainer: provisioningv1.AzureStorageContainerSpec{Uri: "https://backups.blob.core.windows.net/db", SasToken: "restore-sas-token-value"},
	}
	monitor := newReportMocks()
	monitor.stubCall("azure-native:sql:getManagedInstance", resource.PropertyMap{
		"fullyQualifiedDomainName": resource.NewStringProperty("incubsqlmi.abc.database.windows.net"),
	})

	reported := reportOf(t, monitor, azureDb, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:    "AzureManagedDatabase",
		Name:    "my-mi-db",
		Details: map[string]string{"dbName": "my-mi-db_dev_tenant1" + testAzureNameSuffix},
		Import:  boolPtr(false),
	}, reported)
	registered := monitor.registeredValues(t)
	assert.Contains(t, registered, testRandomPassword)
	assert.Contains(t, registered, "restore-sas-token-value")
	assertNoSecrets(t, reported, testRandomPassword, "restore-sas-token-value", "test-client-secret")
}

func TestResourceReportMsSqlDatabase(t *testing.T) {
	mssqlDb := newMsSqlDb("my-db")
	mssqlDb.Spec.SqlServer.SqlAuth.Password = "sql-admin-password-value"
	mssqlDb.Spec.Users = []provisioningv1.DatabaseUserSpec{{Name: "app", Roles: []string{"db_owner"}}}
	monitor := newReportMocks()

	reported := reportOf(t, monitor, mssqlDb, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:    "MsSqlDatabase",
		Name:    "my-db",
		Details: map[string]string{"dbName": "my-db_dev_tenant1"},
		Import:  boolPtr(false),
	}, reported)
	registered := monitor.registeredValues(t)
	assert.Contains(t, registered, testRandomPassword)
	assert.Contains(t, registered, "sql-admin-password-value")
	assertNoSecrets(t, reported, testRandomPassword, "sql-admin-password-value")
}

func TestResourceReportMinioBucket(t *testing.T) {
	bucket := &provisioningv1.MinioBucket{
		ObjectMeta: metav1.ObjectMeta{Name: "my-bucket", Namespace: "qa"},
		Spec: provisioningv1.MinioBucketSpec{
			BucketName:       "files",
			MinioServer:      &provisioningv1.MinioServerSpec{Server: "minio:9000", User: "root", Password: "minio-root-password-value"},
			ProvisioningMeta: provisioningv1.ProvisioningMeta{DomainRef: "example-domain"},
			Exports: []provisioningv1.MinioBucketExportsSpec{{
				BucketName: configMapExport("Storage__Bucket"),
				AccessKey:  kubeSecretExport("Storage__AccessKey"),
				SecretKey:  kubeSecretExport("Storage__SecretKey"),
			}},
		},
	}
	monitor := newReportMocks()

	reported := reportOf(t, monitor, bucket, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "MinioBucket",
		Name:      "my-bucket",
		Namespace: "qa",
		Details:   map[string]string{"bucketName": "files-dev-tenant1"},
		Import:    boolPtr(false),
	}, reported)
	registered := monitor.registeredValues(t)
	assert.Contains(t, registered, testMinioAccessKey, "the keys were exported")
	assert.Contains(t, registered, testMinioSecretKey)
	assertNoSecrets(t, reported, testMinioAccessKey, testMinioSecretKey, "minio-root-password-value")
}

func TestResourceReportAzureBlobContainer(t *testing.T) {
	container := newBlobContainer("my-container")
	container.Spec.Exports = []provisioningv1.AzureBlobContainerExportsSpec{{
		ContainerName:   toConfigMap("Storage__ContainerName"),
		ContainerSasUrl: toConfigMap("Storage__ContainerSasUrl"),
	}}
	monitor := reportMocks{newBlobContainerMocks()}

	reported := reportOf(t, monitor, container, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "AzureBlobContainer",
		Name:      "my-container",
		Namespace: "qa",
		Details: map[string]string{
			"containerName": "files-dev-tenant1",
			"accountName":   "mystorage",
		},
		Import: boolPtr(false),
	}, reported)
	assert.Contains(t, exportedConfigMapData(t, monitor.resourceCaptureMocks)["Storage__ContainerSasUrl"], testSasSignatureMarker,
		"the SAS URL was signed and exported")
	assertNoSecrets(t, reported, testSasSignatureMarker, "sv=2022-11-02")
}

func TestResourceReportKeycloakClient(t *testing.T) {
	client := &provisioningv1.KeycloakClient{
		ObjectMeta: metav1.ObjectMeta{Name: "my-kc-client", Namespace: "qa"},
		Spec: provisioningv1.KeycloakClientSpec{
			ClientName:       "test-client",
			ClientId:         "test-client-id",
			Realm:            "test-realm",
			Enabled:          true,
			ProvisioningMeta: provisioningv1.ProvisioningMeta{DomainRef: "example-domain"},
			Exports: []provisioningv1.KeycloakClientExportsSpec{{
				ClientId:     configMapExport("Auth__ClientId"),
				ClientSecret: kubeSecretExport("Auth__ClientSecret"),
			}},
		},
	}
	monitor := newReportMocks()

	reported := reportOf(t, monitor, client, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "KeycloakClient",
		Name:      "my-kc-client",
		Namespace: "qa",
		Details:   map[string]string{"clientId": "test-client-id-tenant1"},
	}, reported)
	assert.Contains(t, monitor.registeredValues(t), testClientSecret, "the client secret was exported")
	assertNoSecrets(t, reported, testClientSecret)
}

func TestResourceReportEntraUser(t *testing.T) {
	newUser := func() *provisioningv1.EntraUser {
		return &provisioningv1.EntraUser{
			ObjectMeta: metav1.ObjectMeta{Name: "my-entra-user", Namespace: "qa"},
			Spec: provisioningv1.EntraUserSpec{
				UserPrincipalName: "user@example.com",
				DisplayName:       "Example User",
				ProvisioningMeta:  provisioningv1.ProvisioningMeta{DomainRef: "example-domain"},
			},
		}
	}
	want := provisioning.ProvisionedResource{
		Kind:      "EntraUser",
		Name:      "my-entra-user",
		Namespace: "qa",
		Details:   map[string]string{"userPrincipalName": "user@example.com"},
	}

	t.Run("with a given initial password", func(t *testing.T) {
		user := newUser()
		user.Spec.InitialPassword = "entra-initial-password-value"
		monitor := newReportMocks()

		reported := reportOf(t, monitor, user, nil)

		assert.Equal(t, want, reported)
		assert.Contains(t, monitor.registeredValues(t), "entra-initial-password-value")
		assertNoSecrets(t, reported, "entra-initial-password-value")
	})

	t.Run("with a generated initial password", func(t *testing.T) {
		monitor := newReportMocks()

		reported := reportOf(t, monitor, newUser(), nil)

		assert.Equal(t, want, reported)
		assert.Contains(t, monitor.registeredValues(t), testRandomPassword)
		assertNoSecrets(t, reported, testRandomPassword)
	})
}

func TestResourceReportAzureVirtualMachine(t *testing.T) {
	monitor := newReportMocks()

	reported := reportOf(t, monitor, newVm("my-virtual-machine", "dev"), nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "AzureVirtualMachine",
		Name:      "my-virtual-machine",
		Namespace: metav1.NamespaceDefault,
		Details: map[string]string{
			"vmName": "test-vm-dev-tenant1",
			// the id of the random pet, cut to the 15 characters of a computer name; read from the machine's OS
			// profile, which also holds the admin user name and password
			"computerName": "test-vm-dev-ten",
		},
	}, reported)
	registered := monitor.registeredValues(t)
	assert.Contains(t, registered, testRandomPassword, "the admin password was generated")
	assert.Contains(t, registered, "admin-tenant1")
	assertNoSecrets(t, reported, testRandomPassword, "admin-tenant1")
}

func TestResourceReportAzureVirtualDesktop(t *testing.T) {
	avd := newVirtualDesktop("my-virtual-desktop", "dev")
	avd.Spec.VmNumberOfInstances = 2
	monitor := newReportMocks()
	// the session hosts mount the profile share with the storage account's first key
	monitor.stubCall("azure-native:storage:listStorageAccountKeys", resource.PropertyMap{
		"keys": resource.NewArrayProperty([]resource.PropertyValue{
			resource.NewObjectProperty(resource.PropertyMap{"value": resource.NewStringProperty("storage-account-key-value")}),
		}),
	})

	reported := reportOf(t, monitor, avd, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "AzureVirtualDesktop",
		Name:      "my-virtual-desktop",
		Namespace: metav1.NamespaceDefault,
		Details: map[string]string{
			"hostPoolName":  "test-vm" + testAzureNameSuffix,
			"computerNames": "test-vm-0-compu ; test-vm-1-compu",
		},
	}, reported)
	registered := monitor.registeredValues(t)
	assert.Contains(t, registered, testRandomPassword, "the admin passwords were generated")
	assert.Contains(t, registered, "admin-tenant1")
	assertNoSecrets(t, reported, testRandomPassword, "admin-tenant1", "storage-account-key-value")
}

func TestResourceReportAzurePowerShellScript(t *testing.T) {
	script := &provisioningv1.AzurePowerShellScript{
		ObjectMeta: metav1.ObjectMeta{Name: "my-pwsh-script", Namespace: "qa"},
		Spec: provisioningv1.AzurePowerShellScriptSpec{
			ScriptContent:    "Write-Host 'Hello, World!'",
			ProvisioningMeta: provisioningv1.ProvisioningMeta{DomainRef: "example-domain"},
			Exports: []provisioningv1.AzurePowerShellScriptExportsSpec{{
				ScriptOutputs: configMapExport("Script__Outputs"),
			}},
		},
	}
	monitor := newReportMocks()

	reported := reportOf(t, monitor, script, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "AzurePowerShellScript",
		Name:      "my-pwsh-script",
		Namespace: "qa",
		Details:   map[string]string{},
	}, reported)
	assert.Contains(t, monitor.registeredValues(t), testScriptOutput, "the script outputs were exported")
	assertNoSecrets(t, reported, testScriptOutput)
}

func TestResourceReportLocalScript(t *testing.T) {
	script := &provisioningv1.LocalScript{
		ObjectMeta: metav1.ObjectMeta{Name: "my-local-script", Namespace: "qa"},
		Spec: provisioningv1.LocalScriptSpec{
			CreateScriptContent: "echo hello",
			Shell:               provisioningv1.LocalScriptShellPwsh,
			Environment:         map[string]string{"TOKEN": "script-environment-value"},
			ProvisioningMeta:    provisioningv1.ProvisioningMeta{DomainRef: "example-domain"},
			Exports: []provisioningv1.LocalScriptExportsSpec{{
				Domain:       "example-domain",
				ScriptOutput: configMapExport("Script__Output"),
			}},
		},
	}
	monitor := newReportMocks()

	reported := reportOf(t, monitor, script, nil)

	assert.Equal(t, provisioning.ProvisionedResource{
		Kind:      "LocalScript",
		Name:      "my-local-script",
		Namespace: "qa",
		Details:   map[string]string{},
	}, reported)
	registered := monitor.registeredValues(t)
	assert.Contains(t, registered, testScriptOutput, "the script output was exported")
	assert.Contains(t, registered, "script-environment-value")
	assertNoSecrets(t, reported, testScriptOutput, "script-environment-value")
}

func TestReportedDetails(t *testing.T) {
	t.Run("every kind is listed", func(t *testing.T) {
		kinds := []provisioningv1.ProvisioningResourceKind{
			provisioning.ProvisioningResourceKindEntraUser,
			provisioning.ProvisioningResourceKindMinioBucket,
			provisioning.ProvisioningResourceKindAzureBlobContainer,
			provisioning.ProvisioningResourceKindAzureDatabase,
			provisioning.ProvisioningResourceKindAzureManagedDatabase,
			provisioning.ProvisioningResourceKindAzurePowerShellScript,
			provisioning.ProvisioningResourceKindAzureVirtualDesktop,
			provisioning.ProvisioningResourceKindAzureVirtualMachine,
			provisioning.ProvisioningResourceKindHelmRelease,
			provisioning.ProvisioningResourceKindHelmReleaseV2,
			provisioning.ProvisioningResourceKindMsSqlDatabase,
			provisioning.ProvisioningResourceKindLocalScript,
			provisioning.ProvisioningResourceKindKeycloakClient,
		}
		for _, kind := range kinds {
			assert.Contains(t, reportedDetails, kind)
		}
		assert.Len(t, reportedDetails, len(kinds))
	})

	t.Run("no secret value is listed", func(t *testing.T) {
		for kind, details := range reportedDetails {
			for _, detail := range details {
				for _, secret := range []string{"key", "secret", "sas", "password", "admin", "output", "token"} {
					assert.NotContains(t, strings.ToLower(detail), secret, "%s reports %s", kind, detail)
				}
			}
		}
	})

	t.Run("the script kinds report no details", func(t *testing.T) {
		assert.Empty(t, reportedDetails[provisioning.ProvisioningResourceKindAzurePowerShellScript])
		assert.Empty(t, reportedDetails[provisioning.ProvisioningResourceKindLocalScript])
	})
}

func TestReportDetailsAreReadFromWhatWasDeployed(t *testing.T) {
	tenant := newTenant("tenant1", "dev")
	deploy := func(t *testing.T, res provisioning.ProvisioningResource) (*resourceReport, error) {
		t.Helper()
		report := newResourceReport()
		var deployErr error
		runErr := pulumi.RunErr(func(ctx *pulumi.Context) error {
			_, deployErr = deployResource(tenant, nil, res, []pulumi.Resource{}, nil, report, ctx)
			return nil
		}, pulumi.WithMocks("project", "stack", newReportMocks()))
		require.NoError(t, runErr)
		return report, deployErr
	}

	t.Run("a resource that fails to deploy reports no details", func(t *testing.T) {
		hr := newHrV2("my-helm-release-v2", "dev")
		hr.Spec.Release.Chart = nil // neither a chart nor a chart reference: the deploy function refuses it

		report, err := deploy(t, hr)

		require.ErrorContains(t, err, "must define either spec.release.chart or spec.release.chartRef")
		resources := report.resources()
		require.Len(t, resources, 1)
		assert.Empty(t, resources[0].Details)
	})

	t.Run("a resource that deploys reports its details", func(t *testing.T) {
		report, err := deploy(t, newHrV2("my-helm-release-v2", "dev"))

		require.NoError(t, err)
		resources := report.resources()
		require.Len(t, resources, 1)
		assert.Equal(t, "my-helm-release-v2-tenant1", resources[0].Details["fluxReleaseName"])
	})

	t.Run("a deployed resource of another type than the kind's reports only what the spec gives", func(t *testing.T) {
		report := newResourceReport()
		bucket := &provisioningv1.AzureBlobContainer{
			ObjectMeta: metav1.ObjectMeta{Name: "my-container", Namespace: "qa"},
			Spec:       provisioningv1.AzureBlobContainerSpec{StorageAccount: provisioningv1.StorageAccountSpec{AccountName: "mystorage"}},
		}
		entry := report.forResource("AzureBlobContainer", bucket, nil)

		assert.NotPanics(t, func() { reportDetails(entry, bucket, nil) })

		assert.Equal(t, map[string]string{"accountName": "mystorage"}, report.resources()[0].Details)
	})

	t.Run("a nil entry reads nothing", func(t *testing.T) {
		assert.NotPanics(t, func() { reportDetails(nil, newHrV2("my-helm-release-v2", "dev"), nil) })
	})
}

func TestResourceReportEntry(t *testing.T) {
	newEntry := func(kind string) (*resourceReport, *resourceReportEntry) {
		report := newResourceReport()
		res := &provisioningv1.MinioBucket{ObjectMeta: metav1.ObjectMeta{Name: "my-bucket", Namespace: "qa"}}
		return report, report.forResource(kind, res, nil)
	}

	t.Run("a detail that is not listed for the kind is dropped", func(t *testing.T) {
		report, entry := newEntry("MinioBucket")

		entry.detail("accessKey", testMinioAccessKey)
		entry.detail("secretKey", testMinioSecretKey)
		entry.detail(detailDbName, "a database's detail")
		entry.detailOutput("secretKey", pulumi.String(testMinioSecretKey))
		entry.detail(detailBucketName, "files-dev-tenant1")

		assert.Equal(t, map[string]string{"bucketName": "files-dev-tenant1"}, report.resources()[0].Details)
	})

	t.Run("a kind that is not listed reports no details", func(t *testing.T) {
		report, entry := newEntry("SomeNewKind")

		entry.detail(detailBucketName, "files-dev-tenant1")

		assert.Empty(t, report.resources()[0].Details)
	})

	t.Run("an empty detail is left out", func(t *testing.T) {
		report, entry := newEntry("MinioBucket")

		entry.detail(detailBucketName, "")

		assert.Empty(t, report.resources()[0].Details)
	})

	t.Run("a nil report and a nil entry register nothing", func(t *testing.T) {
		var report *resourceReport
		entry := report.forResource("MinioBucket", &provisioningv1.MinioBucket{}, nil)

		assert.Nil(t, entry)
		assert.NotPanics(t, func() {
			entry.detail(detailBucketName, "files-dev-tenant1")
			entry.detailOutput(detailBucketName, pulumi.String("files-dev-tenant1"))
		})
	})

	t.Run("a later run of the program replaces the entry", func(t *testing.T) {
		report, entry := newEntry("MinioBucket")
		entry.detail(detailBucketName, "first-run")

		res := &provisioningv1.MinioBucket{ObjectMeta: metav1.ObjectMeta{Name: "my-bucket", Namespace: "qa"}}
		report.forResource("MinioBucket", res, importAll()).detail(detailBucketName, "second-run")

		resources := report.resources()
		require.Len(t, resources, 1)
		assert.Equal(t, map[string]string{"bucketName": "second-run"}, resources[0].Details)
		assert.Equal(t, boolPtr(true), resources[0].Import)
	})
}

func TestResourceReportImport(t *testing.T) {
	bucket := func(importSetting *bool) *provisioningv1.MinioBucket {
		return &provisioningv1.MinioBucket{
			ObjectMeta: metav1.ObjectMeta{Name: "my-bucket"},
			Spec: provisioningv1.MinioBucketSpec{
				BucketName:       "files",
				ProvisioningMeta: provisioningv1.ProvisioningMeta{DomainRef: "example-domain", Import: importSetting},
			},
		}
	}

	tests := []struct {
		name     string
		stack    *importOptions
		resource *bool
		want     bool
	}{
		{"no import options", nil, nil, false},
		{"the stack doesn't import", importsWith(false), nil, false},
		{"the stack imports", importAll(), nil, true},
		{"the resource opts out of the stack's import", importAll(), boolPtr(false), false},
		{"the resource imports on its own", importsWith(false), boolPtr(true), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reported := reportOf(t, newReportMocks(), bucket(tt.resource), tt.stack)

			if assert.NotNil(t, reported.Import) {
				assert.Equal(t, tt.want, *reported.Import)
			}
		})
	}

	t.Run("a kind that doesn't honor import reports none, whatever the stack's setting", func(t *testing.T) {
		reported := reportOf(t, newReportMocks(), newHrV2("my-helm-release-v2", "dev"), importAll())

		assert.Nil(t, reported.Import)
	})

	t.Run("the kinds that honor import are the stateful ones", func(t *testing.T) {
		var honoring []string
		for kind := range reportedDetails {
			if honorsImport(kind) {
				honoring = append(honoring, string(kind))
			}
		}
		sort.Strings(honoring)
		assert.Equal(t, []string{"AzureBlobContainer", "AzureDatabase", "AzureManagedDatabase", "MinioBucket", "MsSqlDatabase"}, honoring)

		infra := &provisioning.InfrastructureManifests{
			AzureDbs:            []*provisioningv1.AzureDatabase{{}},
			AzureManagedDbs:     []*provisioningv1.AzureManagedDatabase{{}},
			MsSqlDbs:            []*provisioningv1.MsSqlDatabase{{}},
			MinioBuckets:        []*provisioningv1.MinioBucket{{}},
			AzureBlobContainers: []*provisioningv1.AzureBlobContainer{{}},
			HelmReleaseV2s:      []*provisioningv1.HelmReleaseV2{{}},
			LocalScripts:        []*provisioningv1.LocalScript{{}},
		}
		assert.Len(t, statefulResourceMetas(infra), len(honoring), "statefulResourceMetas lists the same kinds")
	})
}

// TestDeployFuncReportsEveryDeclaredResource runs a stack's whole program, and checks that it reports each declared
// resource once, in a stable order, and that reporting registers nothing with the engine.
func TestDeployFuncReportsEveryDeclaredResource(t *testing.T) {
	tenant := newTenant("tenant1", "dev")
	newInfra := func() *provisioning.InfrastructureManifests {
		script := &provisioningv1.LocalScript{
			TypeMeta:   metav1.TypeMeta{Kind: "LocalScript"},
			ObjectMeta: metav1.ObjectMeta{Name: "prepare", Namespace: "qa"},
			Spec: provisioningv1.LocalScriptSpec{
				CreateScriptContent: "echo hello",
				ProvisioningMeta:    provisioningv1.ProvisioningMeta{DomainRef: "example-domain"},
			},
		}
		hr := newHrV2("my-helm-release-v2", "dev")
		hr.TypeMeta = metav1.TypeMeta{Kind: "HelmReleaseV2"}
		hr.Namespace = "qa"
		// The release depends on the script, which is therefore deployed first, out of the declared order.
		hr.Spec.DependsOn = []provisioningv1.ProvisioningResourceIdendtifier{{Kind: provisioning.ProvisioningResourceKindLocalScript, Name: "prepare"}}
		bucket := &provisioningv1.MinioBucket{
			TypeMeta:   metav1.TypeMeta{Kind: "MinioBucket"},
			ObjectMeta: metav1.ObjectMeta{Name: "files", Namespace: "qa"},
			Spec: provisioningv1.MinioBucketSpec{
				BucketName:       "files",
				ProvisioningMeta: provisioningv1.ProvisioningMeta{DomainRef: "example-domain", Import: boolPtr(true)},
			},
		}

		infra := &provisioning.InfrastructureManifests{
			HelmReleaseV2s: []*provisioningv1.HelmReleaseV2{hr},
			LocalScripts:   []*provisioningv1.LocalScript{script},
			MinioBuckets:   []*provisioningv1.MinioBucket{bucket},
		}
		return infra
	}
	run := func(report *resourceReport) reportMocks {
		infra := newInfra()
		monitor := newReportMocks()
		err := pulumi.RunErr(deployFunc(tenant, "example-domain", infra, false, newImportOptions(tenant, infra), report),
			pulumi.WithMocks("dev", "tenant1-example-domain", monitor))
		require.NoError(t, err)
		return monitor
	}
	registered := func(monitor reportMocks) []string {
		monitor.mu.Lock()
		defer monitor.mu.Unlock()
		var names []string
		for typeToken, resources := range monitor.byType {
			for _, res := range resources {
				names = append(names, typeToken+"::"+res.Name)
			}
		}
		sort.Strings(names)
		return names
	}

	report := newResourceReport()
	withReport := run(report)

	assert.Equal(t, []provisioning.ProvisionedResource{
		{
			Kind:      "HelmReleaseV2",
			Name:      "my-helm-release-v2",
			Namespace: "qa",
			Details: map[string]string{
				"fluxReleaseName": "my-helm-release-v2-tenant1",
				"namespace":       "qa",
				"releaseName":     "my-helm-release-tenant1",
				"chart":           "my-chart",
				"version":         "1.0.0",
			},
		},
		{
			Kind:      "LocalScript",
			Name:      "prepare",
			Namespace: "qa",
			Details:   map[string]string{},
		},
		{
			Kind:      "MinioBucket",
			Name:      "files",
			Namespace: "qa",
			Details:   map[string]string{"bucketName": "files-dev-tenant1"},
			Import:    boolPtr(true),
		},
	}, report.resources())

	withoutReport := run(nil)
	assert.Equal(t, registered(withoutReport), registered(withReport), "reporting registers no resource")
}

func TestChangesOf(t *testing.T) {
	summary := func(changes map[string]int) auto.UpdateSummary {
		return auto.UpdateSummary{Version: 222, ResourceChanges: &changes}
	}

	t.Run("each operation the controller has a word for goes to its count", func(t *testing.T) {
		changes := changesOf(summary(map[string]int{"same": 6, "create": 5, "import": 4, "update": 3, "replace": 2, "delete": 1}))

		assert.Equal(t, provisioning.ProvisioningChanges{Created: 5, Imported: 4, Updated: 3, Replaced: 2, Deleted: 1, Unchanged: 6}, changes)
		assert.True(t, changes.Any())
	})

	t.Run("an update that changed nothing", func(t *testing.T) {
		changes := changesOf(summary(map[string]int{"same": 3}))

		assert.Equal(t, provisioning.ProvisioningChanges{Unchanged: 3}, changes)
		assert.False(t, changes.Any())
	})

	t.Run("a destroy", func(t *testing.T) {
		changes := changesOf(summary(map[string]int{"delete": 3}))

		assert.Equal(t, provisioning.ProvisioningChanges{Deleted: 3}, changes)
		assert.True(t, changes.Any())
	})

	t.Run("any other operation counts as updated, so it shows as a change", func(t *testing.T) {
		for _, op := range []string{"read", "read-replacement", "create-replacement", "delete-replaced", "discard",
			"discard-replaced", "remove-pending-replace", "import-replacement", "refresh", "an-operation-of-a-later-pulumi"} {
			changes := changesOf(summary(map[string]int{"same": 2, op: 1}))

			assert.Equal(t, provisioning.ProvisioningChanges{Updated: 1, Unchanged: 2}, changes, op)
			assert.True(t, changes.Any(), op)
		}
	})

	t.Run("a summary without resource changes, as when there was no stack to destroy", func(t *testing.T) {
		changes := changesOf(auto.UpdateSummary{})

		assert.Equal(t, provisioning.ProvisioningChanges{}, changes)
		assert.False(t, changes.Any())
	})
}
