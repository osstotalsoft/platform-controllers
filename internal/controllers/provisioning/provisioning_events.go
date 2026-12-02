package provisioning

import (
	"context"
	"time"

	"k8s.io/klog/v2"
	platformv1 "totalsoft.ro/platform-controllers/pkg/apis/platform/v1alpha1"
)

const (
	tenantProvisioningStartedTopic = "PlatformControllers.ProvisioningController.TenantProvisioningStarted"
	tenantProvisioningWaitingTopic = "PlatformControllers.ProvisioningController.TenantProvisioningWaiting"
)

// The messages published about the provisioning of a domain for a tenant. They are marshalled with their Go field
// names. The first five fields are the same in all of them, and TenantProvisionedSuccessfully and
// TenantProvisioningFailed have consumers that predate the others: fields are only ever added.

// tenantProvisionedSuccessfullyEvent is published after every successful sync of a domain for a tenant, whether or
// not anything changed.
type tenantProvisionedSuccessfullyEvent struct {
	TenantId          string
	TenantName        string
	TenantDescription string
	Platform          string
	Domain            string
	// Changes counts what the sync did, in the provisioner's own resources. The sync changed something, which is also
	// what starts the migrations, when any count other than Unchanged is above zero. All zero when there was nothing
	// to provision and nothing to remove.
	Changes ProvisioningChanges
	// Resources is empty when the domain has no resources for the tenant.
	Resources  []ProvisionedResource
	OccurredAt time.Time
}

// tenantProvisioningFailedEvent is published after every failed sync of a domain for a tenant. The work queue retries
// a failed sync with backoff, so it repeats until the sync succeeds.
type tenantProvisioningFailedEvent struct {
	TenantId          string
	TenantName        string
	TenantDescription string
	Platform          string
	Domain            string
	Error             string
	// Attempt numbers the consecutive tries of the sync, from 1. It starts over after a success.
	Attempt int
	// Resources are the resources declared for the domain, which the failed sync was provisioning. Null when the sync
	// failed before they were read: on a domain dependency cycle.
	Resources  []DeclaredResource
	OccurredAt time.Time
}

// tenantProvisioningStartedEvent is published right before the provisioner runs for a domain of a tenant. A
// TenantProvisionedSuccessfully or a TenantProvisioningFailed follows it.
type tenantProvisioningStartedEvent struct {
	TenantId          string
	TenantName        string
	TenantDescription string
	Platform          string
	Domain            string
	OccurredAt        time.Time
}

// tenantProvisioningWaitingEvent is published when a domain is not provisioned for a tenant because a domain it
// depends on (Domain.spec.dependsOn) is not provisioned yet for that tenant.
type tenantProvisioningWaitingEvent struct {
	TenantId          string
	TenantName        string
	TenantDescription string
	Platform          string
	Domain            string
	// WaitingFor names the domains waited for: the first dependency found not provisioned. Others may follow, each in
	// its own event, once that one is provisioned.
	WaitingFor []string
	OccurredAt time.Time
}

// publishStartedEvent tells that the provisioner is about to run for domain of target. Only tenants have this event.
func (c *ProvisioningController) publishStartedEvent(target ProvisioningTarget, domain string) {
	tenant, ok := target.(*platformv1.Tenant)
	if !ok {
		return
	}
	c.publish(tenantProvisioningStartedTopic, tenantProvisioningStartedEvent{
		TenantId:          tenant.Spec.Id,
		TenantName:        tenant.Name,
		TenantDescription: tenant.Spec.Description,
		Platform:          tenant.GetPlatformName(),
		Domain:            domain,
		OccurredAt:        c.now().UTC(),
	}, tenant.GetPlatformName())
}

// publishWaitingEvent tells that domain of tenant waits for the domains in waitingFor to be provisioned.
func (c *ProvisioningController) publishWaitingEvent(tenant *platformv1.Tenant, domain string, waitingFor []string) {
	c.publish(tenantProvisioningWaitingTopic, tenantProvisioningWaitingEvent{
		TenantId:          tenant.Spec.Id,
		TenantName:        tenant.Name,
		TenantDescription: tenant.Spec.Description,
		Platform:          tenant.GetPlatformName(),
		Domain:            domain,
		WaitingFor:        waitingFor,
		OccurredAt:        c.now().UTC(),
	}, tenant.GetPlatformName())
}

func (c *ProvisioningController) publish(topic string, ev any, platform string) {
	if err := c.messagingPublisher(context.TODO(), topic, ev, platform); err != nil {
		klog.ErrorS(err, "message publisher error")
	}
}

// attemptOf numbers the current try of the sync of domain for tenant, from 1: one more than the times the work queue
// has requeued it after an error since its last success.
func (c *ProvisioningController) attemptOf(tenant *platformv1.Tenant, domain string) int {
	return c.workqueue.NumRequeues(c.tenantDomainKey(tenant, domain)) + 1
}

// declaredResourcesOf lists the resources in infra, or nil when infra is not known.
func declaredResourcesOf(infra *InfrastructureManifests) []DeclaredResource {
	if infra == nil {
		return nil
	}
	return infra.DeclaredResources()
}

// provisionedResourcesOf returns the resources result reports, as a list even when there are none: a consumer tells
// an empty domain, which has an empty list, from a provisioner that reports no list at all.
func provisionedResourcesOf(result ProvisioningResult) []ProvisionedResource {
	if result.Resources == nil {
		return []ProvisionedResource{}
	}
	return result.Resources
}
