# Provisioning Controller — Configuration Guide

The provisioning controller watches `provisioning.totalsoft.ro` custom resources and drives infrastructure provisioning via Pulumi for every platform/tenant combination.

## Helm installation

```bash
helm upgrade --install platform-controllers ./helm \
  --namespace platform-system \
  --create-namespace \
  -f my-values.yaml
```

## Helm values reference

```yaml
global:
  registry: ghcr.io/osstotalsoft/platform-controllers
  tag: "0.0.1"
  imagePullPolicy: IfNotPresent
  imagePullSecrets: "registrykey"
  logLevel: 4                          # verbosity (klog)
  workersCount: 5                      # parallel reconcile workers
  migrationJobTTLSecondsAfterFinished: 86400

  azure:
    enabled: false
    useWorkloadIdentity: false         # set to true to use Workload Identity instead of service principal
    workloadIdentityClientId: ""       # client ID of the user-assigned managed identity (required when useWorkloadIdentity=true)

  backend:
    type: cloud                        # "cloud" | "custom"
    customBackedUrl: ""                # required when type=custom

  vault:
    enabled: false
    address: http://vault.vault:8200

  minio:
    enabled: false
    endpoint: http://minio:9000

  keycloak:
    enabled: false
    url: http://keycloak:8080
    clientId: pulumi

  s3:
    enabled: false
    profile: default

  rusi:
    enabled: false
```

## Required Kubernetes resources

### Secret: `provisioner-secrets`

| Key | Required when | Description |
|-----|--------------|-------------|
| `pulumiAccessToken` | `backend.type=cloud` | Pulumi Cloud access token |
| `pulumiConfigPassphrase` | `backend.type=custom` | State encryption passphrase |
| `vaultAccessToken` | `vault.enabled=true` | Vault token |
| `githubAccessToken` | optional | GitHub token for private Helm chart repos |
| `minioAccessKey` | `minio.enabled=true` | Minio access key |
| `minioSecretKey` | `minio.enabled=true` | Minio secret key |
| `keycloakClientSecret` | `keycloak.enabled=true` | Keycloak client secret |

```bash
kubectl create secret generic provisioner-secrets \
  --from-literal=pulumiAccessToken=pul-xxx \
  --from-literal=vaultAccessToken=hvs.xxx \
  -n platform-system
```

### ConfigMap: `azure-config` (when `azure.enabled=true`)

| Key | Used in | Description |
|-----|---------|-------------|
| `clientId` | service principal only | Azure AD application client ID |
| `location` | both modes | Default Azure region (e.g. `West Europe`) |
| `subscriptionId` | both modes | Azure subscription ID |
| `tenantId` | both modes | Azure AD tenant ID |
| `managedIdentityRG` | both modes | Resource group of the managed identity |
| `managedIdentityName` | both modes | Name of the managed identity |
| `aksOidcIssuerUrl` | both modes, optional | OIDC issuer URL of the AKS cluster (`az aks show -g <rg> -n <aks> --query oidcIssuerProfile.issuerUrl -o tsv`). Required only when a database's `managedIdentities[].serviceAccounts` is set |

```bash
kubectl create configmap azure-config \
  --from-literal=clientId=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx \
  --from-literal=location="West Europe" \
  --from-literal=subscriptionId=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx \
  --from-literal=tenantId=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx \
  --from-literal=managedIdentityRG=my-rg \
  --from-literal=managedIdentityName=my-identity \
  -n platform-system
```

### Secret: `azure-secret` (service principal mode only)

```bash
kubectl create secret generic azure-secret \
  --from-literal=clientSecret=<client-secret> \
  -n platform-system
```

---

## Azure authentication modes

### 1. Service Principal

Set `azure.useWorkloadIdentity=false` (default). Requires `azure-config` ConfigMap and `azure-secret` Secret.

```yaml
global:
  azure:
    enabled: true
    useWorkloadIdentity: false
```

### 2. Workload Identity

Scopes Azure credentials to the `provisioning-controller` ServiceAccount via OIDC federation. The Workload Identity webhook injects `AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, and `AZURE_FEDERATED_TOKEN_FILE` into the pod. The controller reads the token from that file and passes it to both Pulumi providers (`azure-native` and `azuread`) using `useOidc`/`oidcToken`.

**Step 1 — Enable OIDC issuer and Workload Identity on the cluster:**

```bash
az aks update -g <rg> -n <aks> \
  --enable-oidc-issuer \
  --enable-workload-identity
```

**Step 2 — Create a federated credential on the managed identity:**

```bash
OIDC_ISSUER=$(az aks show -g <rg> -n <aks> \
  --query oidcIssuerProfile.issuerUrl -o tsv)

az identity federated-credential create \
  --name provisioning-controller-fedcred \
  --identity-name <managed-identity-name> \
  --resource-group <identity-rg> \
  --issuer $OIDC_ISSUER \
  --subject "system:serviceaccount:<k8s-namespace>:provisioning-controller" \
  --audiences api://AzureADTokenExchange
```

**Step 3 — Set values in Helm:**

```yaml
global:
  azure:
    enabled: true
    useWorkloadIdentity: true
    workloadIdentityClientId: "<managed-identity-client-id>"
```

The Helm chart will:
- Annotate the `provisioning-controller` ServiceAccount with `azure.workload.identity/client-id`
- Label the pod with `azure.workload.identity/use: "true"` so the webhook injects credentials
- Omit `AZURE_CLIENT_ID` and `ARM_CLIENT_ID` from the pod spec (the webhook injects `AZURE_CLIENT_ID` directly)

The `azure-config` ConfigMap is still required for `location`, `subscriptionId`, `tenantId`, `managedIdentityRG`, and `managedIdentityName`. The `clientId` key is not used in this mode.

---

## Pulumi backend

### Pulumi Cloud (default)

```yaml
global:
  backend:
    type: cloud
```

Requires `pulumiAccessToken` in `provisioner-secrets`.

### Self-hosted / custom backend (e.g. S3-compatible)

```yaml
global:
  backend:
    type: custom
    customBackedUrl: "s3://my-bucket?region=ro&endpoint=http://minio:9000&disableSSL=true&s3ForcePathStyle=true"
```

Requires `pulumiConfigPassphrase` in `provisioner-secrets` for state encryption.

---

## Environment variable reference

All values below are injected by the Helm chart. This table is useful when running the controller outside of Helm.

| Variable | Source | Description |
|----------|--------|-------------|
| `NAMESPACE` | pod field | Kubernetes namespace the controller runs in |
| `AZURE_ENABLED` | `azure.enabled` | Enable Azure Pulumi providers |
| `AZURE_USE_WORKLOAD_IDENTITY` | `azure.useWorkloadIdentity` | Use Workload Identity (OIDC) instead of service principal |
| `AZURE_CLIENT_ID` | `azure-config` (SP) / webhook (WI) | Azure AD application or managed identity client ID |
| `AZURE_CLIENT_SECRET` | `azure-secret` | Service principal secret (service principal mode only) |
| `AZURE_FEDERATED_TOKEN_FILE` | webhook | Path to the projected ServiceAccount token file (Workload Identity only, injected automatically) |
| `AZURE_LOCATION` | `azure-config` | Default Azure region |
| `AZURE_SUBSCRIPTION_ID` | `azure-config` | Azure subscription |
| `AZURE_TENANT_ID` | `azure-config` | Azure AD tenant |
| `AZURE_MANAGED_IDENTITY_RG` | `azure-config` | Resource group of the managed identity |
| `AZURE_MANAGED_IDENTITY_NAME` | `azure-config` | Name of the managed identity |
| `AZURE_AKS_OIDC_ISSUER_URL` | `azure-config` (optional) | AKS cluster OIDC issuer trusted by the federated identity credentials created for `managedIdentities[].serviceAccounts` |
| `ARM_CLIENT_ID` | `azure-config` | Client ID for the `azuread` Pulumi provider (service principal mode only) |
| `ARM_CLIENT_SECRET` | `azure-secret` | Secret for the `azuread` provider (service principal mode only) |
| `ARM_TENANT_ID` | `azure-config` | Tenant for the `azuread` provider |
| `VAULT_ENABLED` | `vault.enabled` | Enable Vault integration |
| `VAULT_ADDR` | `vault.address` | Vault server URL |
| `VAULT_TOKEN` | `provisioner-secrets` | Vault access token |
| `MINIO_ENDPOINT` | `minio.endpoint` | Minio server URL |
| `MINIO_ACCESS_KEY` | `provisioner-secrets` | Minio access key |
| `MINIO_SECRET_KEY` | `provisioner-secrets` | Minio secret key |
| `KEYCLOAK_URL` | `keycloak.url` | Keycloak server URL |
| `KEYCLOAK_CLIENT_ID` | `keycloak.clientId` | Keycloak client ID |
| `KEYCLOAK_CLIENT_SECRET` | `provisioner-secrets` | Keycloak client secret |
| `PULUMI_ACCESS_TOKEN` | `provisioner-secrets` | Pulumi Cloud token (cloud backend) |
| `PULUMI_BACKEND_URL` | `backend.customBackedUrl` | Custom backend URL |
| `PULUMI_CONFIG_PASSPHRASE` | `provisioner-secrets` | State encryption passphrase (custom backend) |
| `PULUMI_SKIP_REFRESH` | — | Set to `true` to skip the Pulumi refresh step on each reconcile (faster, less safe) |
| `PULUMI_IMPORT_ALL` | `importAll` | Disaster recovery after losing the Pulumi state: set to `true` to import every stack's existing stateful resources (Azure/managed/MSSQL databases with their SQL logins, users and managed identities, Minio buckets, Azure blob containers with their managed identities, resource groups) instead of creating them. Only resources missing from a stack's state are imported, and a missing stateful resource fails the reconcile. Stacks that imported a SQL login get a second update in the same reconcile, which sets the regenerated login passwords. Turn it off once recovery is done. A tenant's `spec.import` overrides it for that tenant, and a resource's own `spec.import` overrides both (see "Importing existing resources" in the main README) |
| `GITHUB_TOKEN` | `provisioner-secrets` | GitHub token for private Helm chart sources |
| `AWS_PROFILE` | `s3.profile` | AWS/S3 credentials profile |
| `RUSI_ENABLED` | `rusi.enabled` | Enable RUSI sidecar for event publishing |
| `RUSI_GRPC_PORT` | — | RUSI sidecar gRPC port (when RUSI enabled) |
| `WORKERS_COUNT` | `workersCount` | Number of parallel reconcile workers |
| `MIGRATION_JOB_TTL_SECONDS_AFTER_FINISHED` | `migrationJobTTLSecondsAfterFinished` | TTL for completed migration jobs |
| `SKIP_INITIAL_RECONCILE` | `skipInitialReconcile` | Set to `true` to discard the reconcile work items generated by the informers' initial list on startup, so a controller restart doesn't run `pulumi up`/refresh against every existing stack. Resources created or changed while the controller was down are only picked up once something else touches the same tenant/domain again |

---

## Pulumi providers

The controller installs the following Pulumi plugins at startup:

| Provider | Version | Used for |
|----------|---------|---------|
| `azure-native` | v2.92.2 | Azure Resource Manager provisioning |
| `azuread` | v5.53.8 | Azure Entra ID (users, service principals) |
| `kubernetes` | v4.30.0 | Helm releases, Kubernetes resources |
| `vault` | v5.20.0 | HashiCorp Vault secret storage |
| `minio` | v0.16.9 | Minio / S3-compatible buckets |
| `keycloak` | v6.15.0 | Keycloak OpenID Connect clients |
| `mssql` | v0.0.8 | Microsoft SQL Server databases |
| `random` | v4.19.2 | Random value generation |
| `command` | v1.2.1 | Local script execution |

---

## RUSI events

When `RUSI_ENABLED=true` the controller publishes events to the following topics, one per domain of a tenant or of a platform:

| Topic | Fired when |
|-------|-----------|
| `PlatformControllers.ProvisioningController.TenantProvisioningStarted` | The provisioner is about to run for a domain of a tenant |
| `PlatformControllers.ProvisioningController.TenantProvisioningWaiting` | A domain of a tenant waits for a domain it depends on |
| `PlatformControllers.ProvisioningController.TenantProvisionedSuccessfully` | Tenant provisioning succeeded |
| `PlatformControllers.ProvisioningController.TenantProvisioningFailed` | Tenant provisioning failed |
| `PlatformControllers.ProvisioningController.PlatformProvisionedSuccessfully` | Platform provisioning succeeded |
| `PlatformControllers.ProvisioningController.PlatformProvisioningFailed` | Platform provisioning failed |

The messages are JSON objects with the field names below. Fields are only ever added, so a consumer should ignore the ones it doesn't know.

Every message, of this controller and of the others, is published with these metadata entries, which rusi delivers as the message's headers:

| Header | Value |
|--------|-------|
| `nbb-messageId` | A new UUID for each published message. The broker redelivers a message with the same id, so a consumer recognises a redelivery by it. A retried sync publishes a new message, with a new id. |
| `nbb-correlationId` | A new UUID for each published message, not the same as its message id |
| `nbb-source` | `platform-controllers` |

A success is published after every sync, whether or not anything changed. A failed sync is retried with backoff, and publishes a failure every time. Every `TenantProvisioningStarted` is followed by a `TenantProvisionedSuccessfully` or a `TenantProvisioningFailed` for the same tenant and domain, unless the controller stops in between. Nothing is published when a domain is removed from a tenant and its stack is destroyed.

### Tenant events

All four tenant events start with the same fields, and all but the first five were added later:

| Field | Type | Description |
|-------|------|-------------|
| `TenantId` | string | `spec.id` of the Tenant |
| `TenantName` | string | Name of the Tenant |
| `TenantDescription` | string | `spec.description` of the Tenant |
| `Platform` | string | `spec.platformRef` of the Tenant |
| `Domain` | string | The domain that was synced |
| `OccurredAt` | string | When the event was published: UTC, RFC 3339, with up to nine fractional digits |

#### `TenantProvisioningStarted`

Published right before the provisioner runs for the domain, including for a domain that has no resources for the tenant. It has the common fields only.

```json
{
  "TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
  "TenantName": "mf",
  "TenantDescription": "MF",
  "Platform": "one-dev.qa",
  "Domain": "hr-admin",
  "OccurredAt": "2026-11-27T10:15:02.441820412Z"
}
```

#### `TenantProvisioningWaiting`

Published where the `WaitingForDomain` Kubernetes event is recorded on the Tenant: the domain is not provisioned, because a domain it depends on (`Domain.spec.dependsOn`) is not provisioned yet for the tenant. It is published again every time the domain is synced while it waits.

| Field | Type | Description |
|-------|------|-------------|
| `WaitingFor` | string[] | The domains waited for. It names the first dependency found not provisioned; when the domain has more, the next one is named in a later event, once the first is provisioned. |

```json
{
  "TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
  "TenantName": "mf",
  "TenantDescription": "MF",
  "Platform": "one-dev.qa",
  "Domain": "portal",
  "WaitingFor": ["hcm-self-service"],
  "OccurredAt": "2026-11-27T10:15:02.441820412Z"
}
```

#### `TenantProvisionedSuccessfully`

| Field | Type | Description |
|-------|------|-------------|
| `Changes` | object | What the sync did, as counts of the provisioner's own resources: `Created`, `Imported` (existing resources adopted, not created), `Updated`, `Replaced` (deleted and created again), `Deleted`, `Unchanged`. Always present, with all six counts. The sync changed something when any count other than `Unchanged` is above zero, which is also what starts the migration jobs; there is no separate flag for it. All zero when the domain has no resources for the tenant and there was nothing to remove; a domain whose last resource went away reports what was removed in `Deleted`. |
| `Resources` | object[] | One entry per declared provisioning resource, ordered by kind, namespace and name. Empty when the domain has no resources for the tenant. |

The counts of `Changes` are in the provisioner's own resources, not in the declared resources of the domain, so they are usually higher than the number of entries in `Resources`: one declared resource can take several of them (a database with its users, a script with the ConfigMap it exports to), and the provisioner counts its own bookkeeping too (with Pulumi, the stack itself). The message names no stack, project or update number: those belong to the provisioner in use.

Each entry of `Resources` is one declared resource (a `HelmReleaseV2`, an `AzureManagedDatabase` and so on), however many Pulumi resources it took to provision:

| Field | Type | Description |
|-------|------|-------------|
| `Kind` | string | Kind of the provisioning resource |
| `Name` | string | Name of the provisioning resource |
| `Namespace` | string | Namespace of the provisioning resource |
| `Details` | object | What the resource became for this tenant, as strings by name. See the table below. Empty for the kinds that have none. A detail without a value is left out. |
| `Import` | boolean or null | The [import](../../../README.md#importing-existing-resources-disaster-recovery) setting in effect for the resource: its own `spec.import` with the overrides applied, or else the tenant's `spec.import`, or else `PULUMI_IMPORT_ALL`. `null` for the kinds that don't honor import. |

| Kind | `Details` |
|------|-----------|
| `HelmRelease`, `HelmReleaseV2` | `fluxReleaseName` (name of the Flux HelmRelease), `namespace` (its namespace), `releaseName` (name of the Helm release), `chart` and `version`. A `HelmReleaseV2` with a chart reference has `chartRef` instead of the last two, as `<kind>/<namespace>/<name>`, or `<kind>/<name>` when the reference has no namespace. |
| `AzureDatabase`, `AzureManagedDatabase`, `MsSqlDatabase` | `dbName` |
| `MinioBucket` | `bucketName` |
| `AzureBlobContainer` | `containerName`, `accountName` |
| `KeycloakClient` | `clientId` |
| `EntraUser` | `userPrincipalName` |
| `AzureVirtualMachine` | `vmName`, `computerName` |
| `AzureVirtualDesktop` | `hostPoolName`, `computerNames` (the computer names of the session hosts, separated by ` ; ` like the exported `computerName`) |
| `AzurePowerShellScript`, `LocalScript` | None |

The details are names only, read from the resource the provisioner created and from the declared resource's spec. No access key, secret key, SAS URL, client secret, password, admin user name or script output is ever part of a message.

```json
{
  "TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
  "TenantName": "mf",
  "TenantDescription": "MF",
  "Platform": "one-dev.qa",
  "Domain": "hr-admin",
  "Changes": { "Created": 0, "Imported": 0, "Updated": 1, "Replaced": 0, "Deleted": 0, "Unchanged": 6 },
  "Resources": [
    {
      "Kind": "AzureManagedDatabase",
      "Name": "charisma-online-db",
      "Namespace": "qa-hcm",
      "Details": { "dbName": "hcm-charisma-online_one-dev_qa_mf" },
      "Import": false
    },
    {
      "Kind": "HelmReleaseV2",
      "Name": "charisma-online",
      "Namespace": "qa-hcm",
      "Details": {
        "chart": "charisma-online",
        "fluxReleaseName": "charisma-online-mf",
        "namespace": "qa-hcm",
        "releaseName": "charisma-online-mf",
        "version": "2026.3.14"
      },
      "Import": null
    }
  ],
  "OccurredAt": "2026-11-27T10:15:41.906331745Z"
}
```

#### `TenantProvisioningFailed`

| Field | Type | Description |
|-------|------|-------------|
| `Error` | string | The error of the failed sync |
| `Attempt` | number | The number of the try, from 1: one more than the times the work queue has requeued the sync after an error since its last success. A failure that is not retried, a domain dependency cycle, is always attempt 1. |
| `Resources` | object[] or null | The resources declared for the domain, which the failed sync was provisioning, as `Kind`, `Name` and `Namespace` only, in the same order as in a success. `null` when the sync failed before they were read, on a domain dependency cycle. |

```json
{
  "TenantId": "7a0d6a53-6a0c-4a2e-9d55-0d1c7c6f2b11",
  "TenantName": "mf",
  "TenantDescription": "MF",
  "Platform": "one-dev.qa",
  "Domain": "hcm-self-service",
  "Error": "HelmRelease hcm-self-service-mf: timed out waiting for the release to become ready",
  "Attempt": 4,
  "Resources": [
    { "Kind": "HelmReleaseV2", "Name": "hcm-self-service", "Namespace": "qa-hcm" },
    { "Kind": "LocalScript", "Name": "prepare-self-service", "Namespace": "qa-hcm" }
  ],
  "OccurredAt": "2026-11-27T10:21:07.512006608Z"
}
```

### Platform events

`PlatformProvisionedSuccessfully` has `Platform` and `Domain`. `PlatformProvisioningFailed` has `Platform`, `Domain` and `Error`.
