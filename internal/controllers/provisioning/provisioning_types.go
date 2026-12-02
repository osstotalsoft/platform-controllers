package provisioning

// Provisioner provisions the infrastructure of a domain for a target, a platform or a tenant.
type Provisioner interface {
	// Provision brings the infrastructure of domain for target in line with infra. Given no resources, it removes what
	// was provisioned before.
	Provision(target ProvisioningTarget, domain string, infra *InfrastructureManifests) ProvisioningResult
	// IsProvisioned tells whether domain has been provisioned successfully for target, and not removed since. An error
	// means the answer couldn't be determined.
	IsProvisioned(target ProvisioningTarget, domain string) (bool, error)
}

type ProvisioningResult struct {
	Error error
	// Changes counts what provisioning did. All zero on an error, and when there was nothing to provision and nothing
	// to remove.
	Changes ProvisioningChanges
	// Resources reports what each declared resource became for the target, ordered by kind, namespace and name. Empty
	// on an error and when the domain has no resources.
	Resources []ProvisionedResource
}

// HasChanges tells whether provisioning changed anything: whether any of the result's change counts other than
// Unchanged is above zero.
func (r ProvisioningResult) HasChanges() bool {
	return r.Changes.Any()
}

// ProvisioningChanges counts the resources a provisioner manages for a domain by what provisioning did to them. The
// resources are the provisioner's own, which can be more than the domain declares: one declared resource can take
// several of them, and a provisioner may count bookkeeping resources of its own.
type ProvisioningChanges struct {
	// Created counts the resources that did not exist and were created.
	Created int
	// Imported counts the existing resources that were adopted, not created.
	Imported int
	// Updated counts the resources that were changed in place.
	Updated int
	// Replaced counts the resources that were deleted and created again.
	Replaced int
	// Deleted counts the resources that were removed.
	Deleted int
	// Unchanged counts the resources that were left as they were.
	Unchanged int
}

// Any tells whether anything changed: whether any count other than Unchanged is above zero.
func (c ProvisioningChanges) Any() bool {
	return c.Created > 0 || c.Imported > 0 || c.Updated > 0 || c.Replaced > 0 || c.Deleted > 0
}

// DeclaredResource identifies a provisioning resource declared for a domain.
type DeclaredResource struct {
	Kind      string
	Name      string
	Namespace string
}

// ProvisionedResource reports what a declared provisioning resource became for a target. It has one entry per declared
// resource, however many resources the provisioner creates for it, and never holds a secret value.
type ProvisionedResource struct {
	Kind      string
	Name      string
	Namespace string
	// Details are the facts worth showing about what the resource became, such as the name of the database created
	// for the tenant. Which ones there are depends on the kind; the script kinds have none.
	Details map[string]string
	// Import is the import setting in effect for the resource: its own spec.import, with the overrides applied, or
	// else the tenant's, or else the global one. Nil for the kinds that don't honor import.
	Import *bool
}
