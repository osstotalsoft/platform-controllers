package provisioning

import (
	"reflect"
	"sort"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/strings/slices"
	platformv1 "totalsoft.ro/platform-controllers/pkg/apis/platform/v1alpha1"
	provisioningv1 "totalsoft.ro/platform-controllers/pkg/apis/provisioning/v1alpha1"
)

const (
	ProvisioningResourceKindEntraUser             = provisioningv1.ProvisioningResourceKind("EntraUser")
	ProvisioningResourceKindMinioBucket           = provisioningv1.ProvisioningResourceKind("MinioBucket")
	ProvisioningResourceKindAzureBlobContainer    = provisioningv1.ProvisioningResourceKind("AzureBlobContainer")
	ProvisioningResourceKindAzureDatabase         = provisioningv1.ProvisioningResourceKind("AzureDatabase")
	ProvisioningResourceKindAzureManagedDatabase  = provisioningv1.ProvisioningResourceKind("AzureManagedDatabase")
	ProvisioningResourceKindAzurePowerShellScript = provisioningv1.ProvisioningResourceKind("AzurePowerShellScript")
	ProvisioningResourceKindAzureVirtualDesktop   = provisioningv1.ProvisioningResourceKind("AzureVirtualDesktop")
	ProvisioningResourceKindAzureVirtualMachine   = provisioningv1.ProvisioningResourceKind("AzureVirtualMachine")
	ProvisioningResourceKindHelmRelease           = provisioningv1.ProvisioningResourceKind("HelmRelease")
	ProvisioningResourceKindHelmReleaseV2         = provisioningv1.ProvisioningResourceKind("HelmReleaseV2")
	ProvisioningResourceKindMsSqlDatabase         = provisioningv1.ProvisioningResourceKind("MsSqlDatabase")
	ProvisioningResourceKindLocalScript           = provisioningv1.ProvisioningResourceKind("LocalScript")
	ProvisioningResourceKindKeycloakClient        = provisioningv1.ProvisioningResourceKind("KeycloakClient")
)

type InfrastructureManifests struct {
	EntraUsers             []*provisioningv1.EntraUser
	MinioBuckets           []*provisioningv1.MinioBucket
	AzureBlobContainers    []*provisioningv1.AzureBlobContainer
	AzureDbs               []*provisioningv1.AzureDatabase
	AzureManagedDbs        []*provisioningv1.AzureManagedDatabase
	AzurePowerShellScripts []*provisioningv1.AzurePowerShellScript
	HelmReleases           []*provisioningv1.HelmRelease
	HelmReleaseV2s         []*provisioningv1.HelmReleaseV2
	AzureVirtualMachines   []*provisioningv1.AzureVirtualMachine
	AzureVirtualDesktops   []*provisioningv1.AzureVirtualDesktop
	MsSqlDbs               []*provisioningv1.MsSqlDatabase
	LocalScripts           []*provisioningv1.LocalScript
	KeycloakClients        []*provisioningv1.KeycloakClient

	// SecretStore is the secret store of the target's platform, which toVault exports are written to. Nil when the
	// platform doesn't exist. It is not a resource: it doesn't count for IsEmpty.
	SecretStore *SecretStore
}

// SecretStore is a platform's secret store, as the exporters need it.
type SecretStore struct {
	Type platformv1.SecretStoreType
	// AzureKeyVault is the platform's vault when Type is AzureKeyVault, nil otherwise.
	AzureKeyVault *platformv1.AzureKeyVaultSpec
}

type ProvisioningResource interface {
	GetProvisioningMeta() *provisioningv1.ProvisioningMeta
	GetName() string
	GetNamespace() string
	GetObjectKind() schema.ObjectKind
	GetSpec() any
}

// IsEmpty tells whether there are no resources of any kind.
func (infra *InfrastructureManifests) IsEmpty() bool {
	return len(infra.EntraUsers) == 0 &&
		len(infra.MinioBuckets) == 0 &&
		len(infra.AzureBlobContainers) == 0 &&
		len(infra.AzureDbs) == 0 &&
		len(infra.AzureManagedDbs) == 0 &&
		len(infra.AzurePowerShellScripts) == 0 &&
		len(infra.HelmReleases) == 0 &&
		len(infra.HelmReleaseV2s) == 0 &&
		len(infra.AzureVirtualMachines) == 0 &&
		len(infra.AzureVirtualDesktops) == 0 &&
		len(infra.MsSqlDbs) == 0 &&
		len(infra.LocalScripts) == 0 &&
		len(infra.KeycloakClients) == 0
}

// DeclaredResources lists the resources of every kind, ordered by kind, namespace and name: the informers list them
// in no particular order.
func (infra *InfrastructureManifests) DeclaredResources() []DeclaredResource {
	declared := []DeclaredResource{}
	declared = appendDeclared(declared, infra.EntraUsers)
	declared = appendDeclared(declared, infra.MinioBuckets)
	declared = appendDeclared(declared, infra.AzureBlobContainers)
	declared = appendDeclared(declared, infra.AzureDbs)
	declared = appendDeclared(declared, infra.AzureManagedDbs)
	declared = appendDeclared(declared, infra.AzurePowerShellScripts)
	declared = appendDeclared(declared, infra.HelmReleases)
	declared = appendDeclared(declared, infra.HelmReleaseV2s)
	declared = appendDeclared(declared, infra.AzureVirtualMachines)
	declared = appendDeclared(declared, infra.AzureVirtualDesktops)
	declared = appendDeclared(declared, infra.MsSqlDbs)
	declared = appendDeclared(declared, infra.LocalScripts)
	declared = appendDeclared(declared, infra.KeycloakClients)

	sort.Slice(declared, func(i, j int) bool { return declared[i].Before(declared[j]) })
	return declared
}

func appendDeclared[R ProvisioningResource](declared []DeclaredResource, resources []R) []DeclaredResource {
	for _, res := range resources {
		declared = append(declared, DeclaredResourceOf(res))
	}
	return declared
}

// DeclaredResourceOf identifies res. Objects read from an informer may lack their kind
// (https://github.com/kubernetes/client-go/issues/308), which is then the name of their type.
func DeclaredResourceOf(res ProvisioningResource) DeclaredResource {
	kind := res.GetObjectKind().GroupVersionKind().Kind
	if kind == "" {
		kind = reflect.Indirect(reflect.ValueOf(res)).Type().Name()
	}
	return DeclaredResource{Kind: kind, Name: res.GetName(), Namespace: res.GetNamespace()}
}

// Before orders declared resources by kind, namespace and name.
func (r DeclaredResource) Before(other DeclaredResource) bool {
	if r.Kind != other.Kind {
		return r.Kind < other.Kind
	}
	if r.Namespace != other.Namespace {
		return r.Namespace < other.Namespace
	}
	return r.Name < other.Name
}

func (infra *InfrastructureManifests) Get(id provisioningv1.ProvisioningResourceIdendtifier) (ProvisioningResource, bool) {
	switch id.Kind {
	case ProvisioningResourceKindKeycloakClient:
		return findByName(id.Name, infra.KeycloakClients)
	case ProvisioningResourceKindMinioBucket:
		return findByName(id.Name, infra.MinioBuckets)
	case ProvisioningResourceKindAzureBlobContainer:
		return findByName(id.Name, infra.AzureBlobContainers)
	case ProvisioningResourceKindEntraUser:
		return findByName(id.Name, infra.EntraUsers)
	case ProvisioningResourceKindAzureDatabase:
		return findByName(id.Name, infra.AzureDbs)
	case ProvisioningResourceKindAzureManagedDatabase:
		return findByName(id.Name, infra.AzureManagedDbs)
	case ProvisioningResourceKindAzurePowerShellScript:
		return findByName(id.Name, infra.AzurePowerShellScripts)
	case ProvisioningResourceKindHelmRelease:
		return findByName(id.Name, infra.HelmReleases)
	case ProvisioningResourceKindHelmReleaseV2:
		return findByName(id.Name, infra.HelmReleaseV2s)
	case ProvisioningResourceKindAzureVirtualMachine:
		return findByName(id.Name, infra.AzureVirtualMachines)
	case ProvisioningResourceKindAzureVirtualDesktop:
		return findByName(id.Name, infra.AzureVirtualDesktops)
	case ProvisioningResourceKindMsSqlDatabase:
		return findByName(id.Name, infra.MsSqlDbs)
	case ProvisioningResourceKindLocalScript:
		return findByName(id.Name, infra.LocalScripts)
	default:
		return nil, false
	}
}

func findByName[R ProvisioningResource](name string, slice []R) (ProvisioningResource, bool) {
	for _, res := range slice {
		if res.GetName() == name {
			return res, true
		}
	}
	return nil, false
}

func selectItemsInTarget[R ProvisioningResource](platform string, domain string, source []R, target ProvisioningTarget) []R {
	result := []R{}
	for _, res := range source {
		provisioningMeta := res.GetProvisioningMeta()

		if provisioningMeta.Target.Category == provisioningv1.ProvisioningTargetCategoryTenant {
			tenantCategory := MatchTarget(target,
				func(tenant *platformv1.Tenant) string { return tenant.Spec.CategoryRef },
				func(*platformv1.Platform) string { return "" },
			)
			if exludeTenant(provisioningMeta.Target.Filter, target.GetName(), tenantCategory) {
				continue
			}

		}

		targetCategory := MatchTarget(target,
			func(tenant *platformv1.Tenant) provisioningv1.ProvisioningTargetCategory {
				return provisioningv1.ProvisioningTargetCategoryTenant
			},
			func(*platformv1.Platform) provisioningv1.ProvisioningTargetCategory {
				return provisioningv1.ProvisioningTargetCategoryPlatform
			},
		)

		if targetCategory != provisioningMeta.Target.Category {
			continue
		}

		if provisioningMeta.PlatformRef == platform && provisioningMeta.DomainRef == domain {
			result = append(result, res)
		}
	}
	return result
}

func exludeTenant(filter provisioningv1.ProvisioningTargetFilter, tenantName string, tenantCategory string) bool {
	matchValue := tenantName
	if filter.By == provisioningv1.ProvisioningFilterByCategory {
		matchValue = tenantCategory
	}

	valueInList := slices.Contains(filter.Values, matchValue)
	if filter.Kind == provisioningv1.ProvisioningFilterKindBlacklist && valueInList {
		return true
	}

	if filter.Kind == provisioningv1.ProvisioningFilterKindWhitelist && !valueInList {
		return true
	}

	return false
}

func getResourceKeys(res ProvisioningResource) (platform, domain string, target provisioningv1.ProvisioningTargetCategory, ok bool) {
	platform = res.GetProvisioningMeta().PlatformRef
	domain = res.GetProvisioningMeta().DomainRef
	target = res.GetProvisioningMeta().Target.Category

	if len(platform) == 0 || len(domain) == 0 {
		return platform, domain, target, false
	}

	return platform, domain, target, true
}
