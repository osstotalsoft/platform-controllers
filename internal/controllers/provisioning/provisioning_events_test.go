package provisioning

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	jsoniter "github.com/json-iterator/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	platformv1 "totalsoft.ro/platform-controllers/pkg/apis/platform/v1alpha1"
	provisioningv1 "totalsoft.ro/platform-controllers/pkg/apis/provisioning/v1alpha1"
)

const testTenantId = "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11"

// eventObjects is baseObjects, with an id on the tenant: tenant t1 has domains a and b, b depends on a, and both have
// a tenant script.
func eventObjects() []runtime.Object {
	objects := baseObjects()
	tenant := newTenant("t1", "dev", "a", "b")
	tenant.Spec.Id = testTenantId
	objects[1] = tenant
	return objects
}

// newEventsHarness is newDepsHarness with a clock that stands still, in a zone other than UTC.
func newEventsHarness(t *testing.T, objects ...runtime.Object) *depsHarness {
	t.Helper()
	h := newDepsHarness(t, objects...)
	h.c.now = func() time.Time {
		return time.Date(2026, 11, 27, 12, 15, 30, 123000000, time.FixedZone("EET", 2*60*60))
	}
	return h
}

// onlyMessage returns the JSON of the only message published to topic.
func onlyMessage(t *testing.T, h *depsHarness, topic string) string {
	t.Helper()
	messages := h.published(topic)
	require.Len(t, messages, 1, "messages published to %s", topic)
	return asJSON(t, messages[0].data)
}

// asJSON marshals data the way the rusi publisher does.
func asJSON(t *testing.T, data any) string {
	t.Helper()
	raw, err := jsoniter.Marshal(data)
	require.NoError(t, err)
	return string(raw)
}

func TestTenantProvisionedSuccessfullyEvent(t *testing.T) {
	t.Run("carries the result of the provisioner", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		notImporting := false
		h.provision = func(*InfrastructureManifests) ProvisioningResult {
			return ProvisioningResult{
				Changes: ProvisioningChanges{Updated: 1, Unchanged: 6},
				Resources: []ProvisionedResource{
					{
						Kind:      "HelmReleaseV2",
						Name:      "charisma-online",
						Namespace: "qa-hcm",
						Details: map[string]string{
							"fluxReleaseName": "charisma-online-t1",
							"namespace":       "qa-hcm",
							"releaseName":     "charisma-online-t1",
							"chart":           "charisma-online",
							"version":         "2026.3.14",
						},
					},
					{
						Kind:      "MsSqlDatabase",
						Name:      "charisma-online-db",
						Namespace: "qa-hcm",
						Details:   map[string]string{"dbName": "charisma-online_dev_t1"},
						Import:    &notImporting,
					},
				},
			}
		}

		h.sync(t1Key("a"))

		assert.JSONEq(t, `{
			"TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
			"TenantName": "t1",
			"TenantDescription": "t1 description",
			"Platform": "dev",
			"Domain": "a",
			"Changes": {"Created": 0, "Imported": 0, "Updated": 1, "Replaced": 0, "Deleted": 0, "Unchanged": 6},
			"Resources": [
				{
					"Kind": "HelmReleaseV2",
					"Name": "charisma-online",
					"Namespace": "qa-hcm",
					"Details": {
						"chart": "charisma-online",
						"fluxReleaseName": "charisma-online-t1",
						"namespace": "qa-hcm",
						"releaseName": "charisma-online-t1",
						"version": "2026.3.14"
					},
					"Import": null
				},
				{
					"Kind": "MsSqlDatabase",
					"Name": "charisma-online-db",
					"Namespace": "qa-hcm",
					"Details": {"dbName": "charisma-online_dev_t1"},
					"Import": false
				}
			],
			"OccurredAt": "2026-11-27T10:15:30.123Z"
		}`, onlyMessage(t, h, tenantProvisionedSuccessfullyTopic))
	})

	t.Run("with nothing to provision and nothing to remove", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)

		h.sync(t1Key("a"))

		assert.JSONEq(t, `{
			"TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
			"TenantName": "t1",
			"TenantDescription": "t1 description",
			"Platform": "dev",
			"Domain": "a",
			"Changes": {"Created": 0, "Imported": 0, "Updated": 0, "Replaced": 0, "Deleted": 0, "Unchanged": 0},
			"Resources": [],
			"OccurredAt": "2026-11-27T10:15:30.123Z"
		}`, onlyMessage(t, h, tenantProvisionedSuccessfullyTopic))
	})

	t.Run("a domain whose last resource went away reports what was removed", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		h.provision = func(*InfrastructureManifests) ProvisioningResult {
			return ProvisioningResult{Changes: ProvisioningChanges{Deleted: 3}}
		}

		h.sync(t1Key("a"))

		assert.JSONEq(t, `{
			"TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
			"TenantName": "t1",
			"TenantDescription": "t1 description",
			"Platform": "dev",
			"Domain": "a",
			"Changes": {"Created": 0, "Imported": 0, "Updated": 0, "Replaced": 0, "Deleted": 3, "Unchanged": 0},
			"Resources": [],
			"OccurredAt": "2026-11-27T10:15:30.123Z"
		}`, onlyMessage(t, h, tenantProvisionedSuccessfullyTopic))
	})

	t.Run("names no stack, project or update number, and has no flag next to the counts", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		h.provision = func(*InfrastructureManifests) ProvisioningResult {
			return ProvisioningResult{Changes: ProvisioningChanges{Created: 2}, Resources: []ProvisionedResource{{Kind: "LocalScript"}}}
		}

		h.sync(t1Key("a"))

		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(onlyMessage(t, h, tenantProvisionedSuccessfullyTopic)), &fields))
		names := make([]string, 0, len(fields))
		for name := range fields {
			names = append(names, name)
		}
		assert.ElementsMatch(t, []string{"TenantId", "TenantName", "TenantDescription", "Platform", "Domain",
			"Changes", "Resources", "OccurredAt"}, names)
	})

	t.Run("still reads as the message it was before the new fields", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		h.provision = func(*InfrastructureManifests) ProvisioningResult {
			return ProvisioningResult{Changes: ProvisioningChanges{Updated: 1}, Resources: []ProvisionedResource{{Kind: "LocalScript"}}}
		}

		h.sync(t1Key("a"))

		// the message as it was published before, which the PlatformOrchestrator consumes
		type previousMessage struct {
			TenantId          string
			TenantName        string
			TenantDescription string
			Platform          string
			Domain            string
		}
		var previous previousMessage
		require.NoError(t, json.Unmarshal([]byte(onlyMessage(t, h, tenantProvisionedSuccessfullyTopic)), &previous))
		assert.Equal(t, previousMessage{
			TenantId:          testTenantId,
			TenantName:        "t1",
			TenantDescription: "t1 description",
			Platform:          "dev",
			Domain:            "a",
		}, previous)
	})
}

func TestProvisioningChanges(t *testing.T) {
	tests := []struct {
		name    string
		changes ProvisioningChanges
		want    bool
	}{
		{"nothing at all", ProvisioningChanges{}, false},
		{"only unchanged resources", ProvisioningChanges{Unchanged: 7}, false},
		{"a created resource", ProvisioningChanges{Created: 1, Unchanged: 7}, true},
		{"an imported resource", ProvisioningChanges{Imported: 1, Unchanged: 7}, true},
		{"an updated resource", ProvisioningChanges{Updated: 1, Unchanged: 7}, true},
		{"a replaced resource", ProvisioningChanges{Replaced: 1, Unchanged: 7}, true},
		{"a deleted resource", ProvisioningChanges{Deleted: 1}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.changes.Any())
			assert.Equal(t, tt.want, ProvisioningResult{Changes: tt.changes}.HasChanges(), "the result has changes when its counts do")
		})
	}
}

func TestMigrationsStartOnlyWhenTheChangesSaySo(t *testing.T) {
	sync := func(t *testing.T, changes ProvisioningChanges) (migrations int, published ProvisioningChanges) {
		objects := eventObjects()
		objects[1].(*platformv1.Tenant).Spec.Enabled = true
		h := newEventsHarness(t, objects...)
		h.provision = func(*InfrastructureManifests) ProvisioningResult { return ProvisioningResult{Changes: changes} }
		h.c.tenantMigrator = func(string, *platformv1.Tenant, string) error { migrations++; return nil }

		h.sync(t1Key("a"))

		messages := h.published(tenantProvisionedSuccessfullyTopic)
		require.Len(t, messages, 1)
		return migrations, messages[0].data.(tenantProvisionedSuccessfullyEvent).Changes
	}

	t.Run("nothing changed", func(t *testing.T) {
		migrations, published := sync(t, ProvisioningChanges{Unchanged: 5})

		assert.Zero(t, migrations)
		assert.Equal(t, ProvisioningChanges{Unchanged: 5}, published)
		assert.False(t, published.Any(), "a consumer reads the same answer from the published counts")
	})

	t.Run("something changed", func(t *testing.T) {
		migrations, published := sync(t, ProvisioningChanges{Updated: 1, Unchanged: 4})

		assert.Equal(t, 1, migrations)
		assert.Equal(t, ProvisioningChanges{Updated: 1, Unchanged: 4}, published)
		assert.True(t, published.Any(), "a consumer reads the same answer from the published counts")
	})
}

func TestTenantProvisioningFailedEvent(t *testing.T) {
	failing := func(*InfrastructureManifests) ProvisioningResult {
		return ProvisioningResult{Error: errors.New("pulumi up failed")}
	}
	attemptOf := func(t *testing.T, message publishedMessage) int {
		t.Helper()
		return message.data.(tenantProvisioningFailedEvent).Attempt
	}
	// retry waits for the work queue to requeue key after its backoff, and syncs it again.
	retry := func(t *testing.T, h *depsHarness) {
		t.Helper()
		require.Eventually(t, func() bool { return h.c.workqueue.Len() == 1 }, 10*time.Second, time.Millisecond)
		h.c.processNextWorkItem(0)
	}

	t.Run("carries the error, the attempt and the declared resources", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		h.provision = failing

		h.c.workqueue.Add(t1Key("a"))
		h.c.processNextWorkItem(0)

		assert.JSONEq(t, `{
			"TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
			"TenantName": "t1",
			"TenantDescription": "t1 description",
			"Platform": "dev",
			"Domain": "a",
			"Error": "pulumi up failed",
			"Attempt": 1,
			"Resources": [
				{"Kind": "LocalScript", "Name": "script-a", "Namespace": "default"}
			],
			"OccurredAt": "2026-11-27T10:15:30.123Z"
		}`, onlyMessage(t, h, tenantProvisioningFailedTopic))
	})

	t.Run("the attempt rises with every retry, and starts over after a success", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		h.provision = failing

		h.c.workqueue.Add(t1Key("a"))
		h.c.processNextWorkItem(0)
		retry(t, h)
		retry(t, h)

		failures := h.published(tenantProvisioningFailedTopic)
		require.Len(t, failures, 3)
		assert.Equal(t, []int{1, 2, 3}, []int{attemptOf(t, failures[0]), attemptOf(t, failures[1]), attemptOf(t, failures[2])})

		h.mu.Lock()
		h.provision = nil
		h.mu.Unlock()
		retry(t, h)
		require.Len(t, h.published(tenantProvisionedSuccessfullyTopic), 1)

		h.mu.Lock()
		h.provision = failing
		h.mu.Unlock()
		h.c.workqueue.Add(t1Key("a"))
		h.c.processNextWorkItem(0)

		failures = h.published(tenantProvisioningFailedTopic)
		require.Len(t, failures, 4)
		assert.Equal(t, 1, attemptOf(t, failures[3]))
	})

	t.Run("a failure to start the migrations is a failure with the declared resources", func(t *testing.T) {
		objects := eventObjects()
		objects[1].(*platformv1.Tenant).Spec.Enabled = true
		h := newEventsHarness(t, objects...)
		h.provision = func(*InfrastructureManifests) ProvisioningResult {
			return ProvisioningResult{Changes: ProvisioningChanges{Created: 1}, Resources: []ProvisionedResource{{Kind: "LocalScript", Name: "script-a"}}}
		}
		h.c.tenantMigrator = func(string, *platformv1.Tenant, string) error { return errors.New("cannot create the migration job") }

		h.c.workqueue.Add(t1Key("a"))
		h.c.processNextWorkItem(0)

		failed := h.published(tenantProvisioningFailedTopic)
		require.Len(t, failed, 1)
		event := failed[0].data.(tenantProvisioningFailedEvent)
		assert.Equal(t, "cannot create the migration job", event.Error)
		assert.Equal(t, []DeclaredResource{{Kind: "LocalScript", Name: "script-a", Namespace: metav1.NamespaceDefault}}, event.Resources)
		assert.Empty(t, h.published(tenantProvisionedSuccessfullyTopic))
	})

	t.Run("a dependency cycle fails before the resources are read", func(t *testing.T) {
		objects := eventObjects()
		objects[2] = newDomain("a", "dev", "b")
		h := newEventsHarness(t, objects...)

		h.c.workqueue.Add(t1Key("b"))
		h.c.processNextWorkItem(0)

		assert.JSONEq(t, `{
			"TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
			"TenantName": "t1",
			"TenantDescription": "t1 description",
			"Platform": "dev",
			"Domain": "b",
			"Error": "domain dependency cycle: b -> a -> b",
			"Attempt": 1,
			"Resources": null,
			"OccurredAt": "2026-11-27T10:15:30.123Z"
		}`, onlyMessage(t, h, tenantProvisioningFailedTopic))
		assert.Empty(t, h.published(tenantProvisioningStartedTopic), "the provisioner never ran")
	})

	t.Run("still reads as the message it was before the new fields", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		h.provision = failing

		h.c.workqueue.Add(t1Key("a"))
		h.c.processNextWorkItem(0)

		type previousMessage struct {
			TenantId          string
			TenantName        string
			TenantDescription string
			Platform          string
			Domain            string
			Error             string
		}
		var previous previousMessage
		require.NoError(t, json.Unmarshal([]byte(onlyMessage(t, h, tenantProvisioningFailedTopic)), &previous))
		assert.Equal(t, previousMessage{
			TenantId:          testTenantId,
			TenantName:        "t1",
			TenantDescription: "t1 description",
			Platform:          "dev",
			Domain:            "a",
			Error:             "pulumi up failed",
		}, previous)
	})
}

func TestTenantProvisioningStartedEvent(t *testing.T) {
	t.Run("is published before the provisioner runs, and a success follows", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)

		h.sync(t1Key("a"))

		assert.Equal(t, []string{tenantProvisioningStartedTopic, tenantProvisionedSuccessfullyTopic}, h.publishedTopics())
		assert.JSONEq(t, `{
			"TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
			"TenantName": "t1",
			"TenantDescription": "t1 description",
			"Platform": "dev",
			"Domain": "a",
			"OccurredAt": "2026-11-27T10:15:30.123Z"
		}`, onlyMessage(t, h, tenantProvisioningStartedTopic))
		assert.Zero(t, h.published(tenantProvisioningStartedTopic)[0].provisionedYet, "published before the provisioner ran")
		assert.Equal(t, 1, h.published(tenantProvisionedSuccessfullyTopic)[0].provisionedYet, "published after the provisioner ran")
	})

	t.Run("a failure follows it when the provisioner fails", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		h.provision = func(*InfrastructureManifests) ProvisioningResult {
			return ProvisioningResult{Error: errors.New("pulumi up failed")}
		}

		h.c.workqueue.Add(t1Key("a"))
		h.c.processNextWorkItem(0)

		assert.Equal(t, []string{tenantProvisioningStartedTopic, tenantProvisioningFailedTopic}, h.publishedTopics())
	})

	t.Run("is published for a domain without resources too", func(t *testing.T) {
		objects := eventObjects()
		objects = append(objects[:4], objects[5]) // drop script-a
		h := newEventsHarness(t, objects...)

		h.sync(t1Key("a"))

		assert.Equal(t, []string{tenantProvisioningStartedTopic, tenantProvisionedSuccessfullyTopic}, h.publishedTopics())
	})

	t.Run("is not published when the resources can't be read", func(t *testing.T) {
		objects := eventObjects()
		objects[1].(*platformv1.Tenant).Spec.CategoryRef = "missing-category"
		h := newEventsHarness(t, objects...)

		h.c.workqueue.Add(t1Key("a"))
		h.c.processNextWorkItem(0)

		assert.Empty(t, h.publishedTopics(), "the provisioner never ran, and nothing follows a start")
		assert.Empty(t, h.provisionedTargets())
	})

	t.Run("is not published when a domain is removed from a tenant", func(t *testing.T) {
		objects := eventObjects()
		objects[1].(*platformv1.Tenant).Spec.DomainRefs = []string{"b"}
		h := newEventsHarness(t, objects...)

		h.sync(t1Key("a"))

		assert.Equal(t, []string{"t1/a"}, h.provisionedTargets(), "the domain is cleaned up")
		assert.Empty(t, h.publishedTopics())
	})
}

func TestTenantProvisioningWaitingEvent(t *testing.T) {
	t.Run("names the domain waited for", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)

		h.sync(t1Key("b"))

		assert.Equal(t, []string{tenantProvisioningWaitingTopic}, h.publishedTopics())
		assert.JSONEq(t, `{
			"TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
			"TenantName": "t1",
			"TenantDescription": "t1 description",
			"Platform": "dev",
			"Domain": "b",
			"WaitingFor": ["a"],
			"OccurredAt": "2026-11-27T10:15:30.123Z"
		}`, onlyMessage(t, h, tenantProvisioningWaitingTopic))
		assert.Len(t, eventsWithReason(h.events(), WaitingForDomainReason), 1, "next to the Kubernetes event")
		assert.Empty(t, h.provisionedTargets())
	})

	t.Run("is published every time the domain is synced while it waits, then the domain proceeds", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)

		h.sync(t1Key("b"))
		h.sync(t1Key("b"))
		h.sync(t1Key("a"))
		h.sync(t1Key("b"))

		assert.Equal(t, []string{
			tenantProvisioningWaitingTopic,
			tenantProvisioningWaitingTopic,
			tenantProvisioningStartedTopic, tenantProvisionedSuccessfullyTopic,
			tenantProvisioningStartedTopic, tenantProvisionedSuccessfullyTopic,
		}, h.publishedTopics())
	})

	t.Run("is not published for a domain whose dependency is provisioned", func(t *testing.T) {
		h := newEventsHarness(t, eventObjects()...)
		h.alreadyProvisioned["a"] = true

		h.sync(t1Key("b"))

		assert.Empty(t, h.published(tenantProvisioningWaitingTopic))
	})
}

func TestPlatformProvisioningEventsAreUnchanged(t *testing.T) {
	objects := append(eventObjects(),
		newLocalScript("platform-b", "dev", "b", provisioningv1.ProvisioningTargetCategoryPlatform))

	t.Run("success", func(t *testing.T) {
		h := newEventsHarness(t, objects...)
		h.provision = func(*InfrastructureManifests) ProvisioningResult {
			return ProvisioningResult{Changes: ProvisioningChanges{Created: 1}, Resources: []ProvisionedResource{{Kind: "LocalScript"}}}
		}

		h.sync(encodeKey("dev", "", "b"))

		assert.Equal(t, []string{platformProvisionedSuccessfullyTopic}, h.publishedTopics(), "a platform has no started event")
		assert.JSONEq(t, `{"Platform": "dev", "Domain": "b"}`, onlyMessage(t, h, platformProvisionedSuccessfullyTopic))
	})

	t.Run("failure", func(t *testing.T) {
		h := newEventsHarness(t, objects...)
		h.provision = func(*InfrastructureManifests) ProvisioningResult {
			return ProvisioningResult{Error: errors.New("pulumi up failed")}
		}

		h.c.workqueue.Add(encodeKey("dev", "", "b"))
		h.c.processNextWorkItem(0)

		assert.Equal(t, []string{platformProvisioningFailedTopic}, h.publishedTopics())
		assert.JSONEq(t, `{"Platform": "dev", "Domain": "b", "Error": "pulumi up failed"}`,
			onlyMessage(t, h, platformProvisioningFailedTopic))
	})
}

func TestDeclaredResources(t *testing.T) {
	t.Run("lists every kind, ordered by kind, namespace and name", func(t *testing.T) {
		named := func(name, namespace string) metav1.ObjectMeta {
			return metav1.ObjectMeta{Name: name, Namespace: namespace}
		}
		infra := &InfrastructureManifests{
			EntraUsers:             []*provisioningv1.EntraUser{{ObjectMeta: named("user", "ns")}},
			MinioBuckets:           []*provisioningv1.MinioBucket{{ObjectMeta: named("bucket", "ns")}},
			AzureBlobContainers:    []*provisioningv1.AzureBlobContainer{{ObjectMeta: named("container", "ns")}},
			AzureDbs:               []*provisioningv1.AzureDatabase{{ObjectMeta: named("db", "ns")}},
			AzureManagedDbs:        []*provisioningv1.AzureManagedDatabase{{ObjectMeta: named("managed-db", "ns")}},
			AzurePowerShellScripts: []*provisioningv1.AzurePowerShellScript{{ObjectMeta: named("pwsh", "ns")}},
			HelmReleases:           []*provisioningv1.HelmRelease{{ObjectMeta: named("release", "ns")}},
			HelmReleaseV2s: []*provisioningv1.HelmReleaseV2{
				{ObjectMeta: named("release-b", "ns-a")},
				{ObjectMeta: named("release-a", "ns-b")},
				{ObjectMeta: named("release-a", "ns-a")},
			},
			AzureVirtualMachines: []*provisioningv1.AzureVirtualMachine{{ObjectMeta: named("vm", "ns")}},
			AzureVirtualDesktops: []*provisioningv1.AzureVirtualDesktop{{ObjectMeta: named("avd", "ns")}},
			MsSqlDbs:             []*provisioningv1.MsSqlDatabase{{ObjectMeta: named("mssql-db", "ns")}},
			LocalScripts:         []*provisioningv1.LocalScript{{ObjectMeta: named("script", "ns")}},
			KeycloakClients:      []*provisioningv1.KeycloakClient{{ObjectMeta: named("client", "ns")}},
		}

		// none of the objects has its kind set, like the ones read from an informer
		assert.Equal(t, []DeclaredResource{
			{Kind: "AzureBlobContainer", Name: "container", Namespace: "ns"},
			{Kind: "AzureDatabase", Name: "db", Namespace: "ns"},
			{Kind: "AzureManagedDatabase", Name: "managed-db", Namespace: "ns"},
			{Kind: "AzurePowerShellScript", Name: "pwsh", Namespace: "ns"},
			{Kind: "AzureVirtualDesktop", Name: "avd", Namespace: "ns"},
			{Kind: "AzureVirtualMachine", Name: "vm", Namespace: "ns"},
			{Kind: "EntraUser", Name: "user", Namespace: "ns"},
			{Kind: "HelmRelease", Name: "release", Namespace: "ns"},
			{Kind: "HelmReleaseV2", Name: "release-a", Namespace: "ns-a"},
			{Kind: "HelmReleaseV2", Name: "release-b", Namespace: "ns-a"},
			{Kind: "HelmReleaseV2", Name: "release-a", Namespace: "ns-b"},
			{Kind: "KeycloakClient", Name: "client", Namespace: "ns"},
			{Kind: "LocalScript", Name: "script", Namespace: "ns"},
			{Kind: "MinioBucket", Name: "bucket", Namespace: "ns"},
			{Kind: "MsSqlDatabase", Name: "mssql-db", Namespace: "ns"},
		}, infra.DeclaredResources())
	})

	t.Run("no resources give an empty list", func(t *testing.T) {
		declared := (&InfrastructureManifests{}).DeclaredResources()

		assert.NotNil(t, declared)
		assert.Empty(t, declared)
	})

	t.Run("the kind an object has is used", func(t *testing.T) {
		script := &provisioningv1.LocalScript{
			TypeMeta:   metav1.TypeMeta{Kind: "LocalScript"},
			ObjectMeta: metav1.ObjectMeta{Name: "script", Namespace: "ns"},
		}

		assert.Equal(t, DeclaredResource{Kind: "LocalScript", Name: "script", Namespace: "ns"}, DeclaredResourceOf(script))
	})
}
