# Architecture

English | [中文文档](architecture_zh.md)

DToken-Go centers on a stateful authentication engine. Public contracts support replaceable components, independent services compose capabilities, and HTTP adapters integrate frameworks. This document describes responsibilities and connections; see [source layout](source-layout.md) for code locations.

## Responsibilities

| Area | Location | Responsibility |
| --- | --- | --- |
| Application entry | Root dtoken package | Auth instance APIs, application Builder, public options and types |
| Registry access | Root registry.go and default_*.go | Automatic registration, AuthType selection and default calls |
| Core authentication | internal/engine | Authentication state, Session, terminals, and core lifecycle |
| Assembly | internal/builder | Generic component assembly and bundled default factories |
| Public foundations | contract, config, errors, event | Contracts, shared models, configuration, errors, and event services |
| Independent capabilities | nonce, oauth2, ticket, shortkey | Explicitly composed implementations and service wrappers |
| HTTP integration | httpauth, httpauth/context, integrations | Common checks, request scope, and framework adapters |
| Components | storage, codec, generator, logging, pool | Replaceable infrastructure implementations |

SSO retains its own modules and lifecycle. See the [SSO documentation](../../sso/README.md) for its internal design.

## Dependency direction

This diagram shows primary dependencies, omitting some configuration, error, and utility dependencies. Solid arrows indicate use; dotted arrows indicate contract implementation. Applications establish runtime service bindings.

```mermaid
flowchart TD
    App["Application"] --> Auth["Root Auth"]
    App --> Registry["Root registry / AuthType / default APIs"]
    Registry --> Engine
    Auth --> Engine["internal/engine"]
    App --> Framework["integrations"]
    Framework --> HTTP["httpauth / httpauth/context"]
    HTTP --> Engine
    HTTP --> CapabilityContracts["contract capability interfaces"]
    App --> Services["nonce / oauth2 / ticket / shortkey"]
    Services -.-> CapabilityContracts
    Services --> Contracts["Component contracts and shared models"]
    Engine --> Contracts
    Components["storage / codec / generator / logging / pool"] -.-> Contracts
```

- The engine depends on contracts, not concrete components, capabilities, or frameworks.
- Shared HTTP code depends on capability service interfaces, without importing implementations.
- The root owns the shared registry; Build registers automatically, BuildInstance remains isolated,.
- The root Builder is an assembly entry and can select bundled components. Component selection stays outside engine operations.

See [modular design](modular.md) for complete dependency rules and Go module releases. These layers describe responsibilities, not a requirement for one Go module per layer.

## Assembly path

1. Applications configure instances through the root NewBuilder, choosing components, factories, and engine options.
2. The root Builder owns mutable configuration and component selections. Missing factories use functions from internal/builder/defaults.go; internal/builder.Build validates a configuration snapshot, resolves components, and constructs Manager.
3. Build registers and returns Auth; BuildInstance returns an unregistered Auth. Applications use instance operations, AuthType selectors, or default package functions; custom integrations may access Manager.
4. Applications separately create capability Managers or Servers and their Services. Bundled services can use an Auth configuration snapshot, Storage, Codec, and event emitter.
5. HTTP applications inject engines through WithAuth or WithManager and bind services through WithCapabilities. Registry lookup requires an explicit WithManagerResolver.

Only the root package defines a fluent Builder. internal/builder contains the stateless assembly function and bundled factories in defaults.go, without maintaining another Builder. Core configuration is validated once during assembly. Each factory still receives its own configuration copy so user callbacks cannot mutate sibling components or the running engine. Independent capabilities are not reintroduced into the core as Builder switches.

## Request and capability calls

| Call style | Main path |
| --- | --- |
| Instance operation | Application → Auth → engine → component contracts |
| Global operation | Application → root default/selected facade → shared registry → registered engine |
| HTTP core authentication | Framework adapter → shared HTTP checks or request context → engine |
| HTTP capability operation | Framework request entry → bound capability interface → service implementation |
| Direct capability operation | Application → explicitly constructed service → borrowed components |

Service interfaces isolate HTTP from implementations; they do not imply automatic discovery, construction, or ownership. Event emitters connect notifications from the engine and capabilities. Listener dispatch lives in event.

Manager organizes account coordination, Token maintenance, and runtime shutdown state within one implementation package. See the [engine file index](source-layout.md#engine-file-index). Correctness of concurrency, storage operations, and business flows is verified separately during feature reviews.

## Token storage and validation

Permissions and roles are resolved on demand. Token authorization validates credentials and builds `AccessSubject` before consulting the provider, without preloading Session. Session is read only when the provider is absent or returns nil; combined checks share that read and skip roles after permission rejection. Full introspection retains its separate Session validation.

Token primary values use the private `dtm:2:` mapping: only login generation AccessID and account ID; revoked records use the separate `dtr:1:` prefix to retain ownership. Logout, kickout, replacement, and inactivity retain separate state strings. TTL determines natural expiry. `IsLogin`, `CheckLogin`, `GetLoginID`, and login-only HTTP checks do not load or decode full Token details, Extra, or Session. Validation needs one primary GET, plus one activity GET when inactivity checking applies. Maintenance costs are separate.

`token-detail:<accessID>` holds `dtk:2:` fixed-field details, including AuthType, device, timeout settings, and terminal association, for operations needing full context. Issuance writes details before publishing the mapping; renewal maintains associated lifetimes, and retirement removes details. The primary record has no activity mode. Manager configuration (`ActiveTimeout > 0 || DynamicActiveTimeout`) determines whether to read activity. Activity stores a seconds timestamp, or `timestamp,timeoutSeconds` for explicit overrides. Only necessary numbers are parsed. `DynamicActiveTimeout` defaults off; nonzero login overrides require opt-in. Negative overrides use `timestamp,-1`. Dynamic mode reads a policy record even for a disabled token and preserves its TTL across renewal.

Basic checks return inactivity errors and submit coalesced state/session/refresh cleanup and events to the pool. Cleanup rechecks generation and activity under the account lock. Pool absence or rejection leaves cleanup to later login pruning, refresh, or retirement without delaying the result. Successful checks still maintain activity; necessary updates fall back inline without loading details or extending TTL. Optional renewal loads details on demand in the worker. A custom Pool executing tasks inline also executes maintenance on the caller's thread.

Non-nil Extra creates a separate `token-extra:<accessID>` record using the configured Codec; empty maps are preserved. Token details, introspection, and refresh issuance load it when needed. Renewal maintains its lifetime, and logout, kickout, replacement, and refresh revocation remove it. Missing or corrupt extensions cause detail reads to fail without independently invalidating the primary credential or blocking logout. Account disabling retains its existing revoked-credential metadata behavior.

Sessions, refresh credentials, and capability objects still use Codec. Namespaces remain `{encoded KeyPrefix}{encoded AuthType}v2:`. Use `migration.PrepareAuthUpgrade` for unversioned data, or `migration.PrepareRuntimeTokenUpgrade` to convert existing versioned compact credentials into a different empty prefix during a stopped-writer cutover. Runtime does not decode old primary payloads; do not mix old and new writers in the same namespace. Missing or damaged details do not independently invalidate the mapping, but detail-dependent operations fail. See [offline migration](namespace-copy.md). Dynamic-policy and lifecycle regression tests cover this layout; previous benchmarks do not measure its performance.

## Independent capability operations

Independent capabilities coordinate writes only for the credential involved: ShortKey serializes creation, confirmation, consumption, and revocation per key; Ticket does the same for ordinary-storage consumption and revocation. Lock entries are reclaimed after holders and waiters leave. This coordination is local to one Manager and does not replace cross-instance atomic storage capabilities.

Ticket, ShortKey, and OAuth2 Service revocation reuse the record processed by the internal operation to emit events, avoiding extra credential reads and decoding. Each normal revocation reads once; pending ShortKeys retain their existing event fields. OAuth2 combines access-token and refresh-token removal into one Delete call without requiring multi-key transactions. Public APIs and one-time consumption checks remain unchanged.

## Public API and lifecycle boundaries

Applications prefer Auth; Manager is a supported advanced API. Engine type aliases exposed by the root remain public APIs, with compatibility obligations even when their implementation path is internal. Shared models such as TokenInfo, Session, and TerminalInfo are declared in contract.

Auth facades, registry registration, and framework bindings may share one engine. Capability services borrow components, and event bindings do not transfer ownership. [API and lifecycle](api-lifecycle.md) is the source for construction, sharing, replacement, and shutdown contracts.

## Documentation responsibilities

| Document | Maintained content |
| --- | --- |
| This document | Responsibilities, dependencies, and assembly paths |
| [Source layout](source-layout.md) | Directories, file responsibilities, and code placement rules |
| [Modular design](modular.md) | Dependency constraints, Go module boundaries, and structural checks |
| [API and lifecycle](api-lifecycle.md) | Public APIs, component ownership, instance sharing, and shutdown |
| [Migration guide](module-migration.md) | Old-path migration, release ordering, and consumer verification |

Feature details live in [authentication](../guide/core/authentication.md), [Session and terminals](../guide/core/session-terminal.md), [permissions and roles](../guide/core/permission.md), [refresh tokens](../guide/security/refresh-token.md), and [auto-renewal design](auto-renew.md). [contract/model.go](../../contract/model.go) defines public shared models; [internal_token_mapping.go](../../internal/engine/internal_token_mapping.go) defines the private token primary format. Storage namespaces are described in the [configuration guide](../guide/reference/configuration.md).
