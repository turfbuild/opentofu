# x — OpenTofu extensions

`x` is a set of OpenTofu extensions: a stable library facade over OpenTofu's
internal packages, for programs that consume OpenTofu as a Go library rather
than as a CLI. It re-exports selected internal types and wraps selected
internal functionality behind a small, deliberate API surface, so that library
consumers do not couple themselves to internal package layouts.

## Packages

| Package | Purpose |
| --- | --- |
| `x/addrs` | The address vocabulary: resources, modules, instance keys, resource modes, reference subjects (including `self`, `caller`, type keywords and provider-defined function calls), targets, providers and provider configurations, and an `oci:` module source address taken apart (`OCIModuleSource`) |
| `x/backend` (+ `x/backend/init`) | State-storage backends and the backend registry |
| `x/builtinproviders` | Built-in providers (`terraform_data` and the `terraform` provider's functions) served as go-plugin provider servers, and an action-only built-in provider served from a host's own definitions. The `terraform_data` served is Terraform 1.16's, with the `store` block, and `terraform_remote_state` reads with the host credentials and state encryption the serving process supplies (`Host`) |
| `x/cliconfig` | Host credentials and service discovery, as the CLI assembles them |
| `x/configs` | Configuration loading and parsing, module installation, schema and block types, variables files, reference extraction. A loader returns the first error of a load as a Go error and drops its warnings; `LoadConfigWarnings` and `LoadConfigWithSnapshotWarnings` hand back the warnings too ("Provider configuration for_each matches resource", say), the error unchanged. An `oci:` module package installs with the CLI configuration's OCI credentials; a configuration in error, or a `TF_CLI_CONFIG_FILE` that cannot be opened, refuses that fetch where `tofu` warns and continues. An `oci:` module source address is pinned to the manifest it selects (`ResolveModuleSource`) and its whole package fetched into a directory (`FetchModulePackage`), for a host that takes a root module from a registry. `SetTerraformVersion` names the Terraform version the host is compatible with, and a `.tf` or `.tf.json` file's `required_version` that excludes it then refuses the module; unset, as in `tofu`, it is ignored |
| `x/depsfile` | The dependency lock file (`.terraform.lock.hcl`): reading, writing, the lock types |
| `x/encryption` | State encryption: the encryption a root module's block and `TF_ENCRYPTION` configure, built against the module's static evaluator; its per-target overlays, read status and disabled values |
| `x/jsonplan` | The canonical `tofu show -json` plan marshaller and its document types |
| `x/jsonstate` | The canonical `tofu show -json` state marshaller and its document types |
| `x/lang` | HCL evaluation through a caller-implemented `Data`: expressions, blocks (with `dynamic` expansion), references, value marks, repetition meta-argument checks |
| `x/objchange` | Proposed-new and provider-less planned values, schema-driven sensitivity marks, the legacy-SDK refresh repair, the planned-against-actual compatibility check |
| `x/ocitest` | Test support, for this module's tests and a consumer's: a token-authenticating OCI registry over image layouts, and the layouts a module package and a provider install from |
| `x/plans` | Plan types, change actions and reasons |
| `x/providers` | Provider installation as `tofu init` installs: from the CLI configuration's `provider_installation` (direct, filesystem, network and OCI mirrors; `dev_overrides` reported for the host's launch) or the implied local mirrors, against a lock file's selections or none. A configuration in error, or a `TF_CLI_CONFIG_FILE` that cannot be opened, is refused where `tofu` warns and continues |
| `x/refactoring` | `moved` and `removed` statements |
| `x/state` | State types, state managers, `check_results` |
| `x/statefile` | State file reading/writing |
| `x/tofu` | Aggregate provider-schema sets for the JSON marshallers; `ignore_changes` over explicit rules (`ProcessIgnoreChanges`, `TraversalToPath`) |

## Design rules

- Packages under `x/` expose **type aliases** and **thin wrappers** — no
  behavioral forks of the internals they cover. A wrapper may restate a
  sequence the CLI performs when a library host has to do the same thing and
  the CLI's own copy is unreachable; its doc comment names the CLI function it
  mirrors.
- The API works in terms of exported types (`cty.Value`, `hcl.Body`,
  `configschema.Block` via the `x/configs` aliases), so callers never need to
  import an `internal/` path.
- **One home per identifier.** A name is exported from exactly one package;
  every address type lives in `x/addrs`, and other packages' signatures use it.
- **Surface follows use.** An identifier is added when a consumer needs it,
  when the next piece of planned consumer work needs it, or to complete a
  sub-API that is already nearly mirrored (an enum missing one member, a block
  vocabulary missing one type). Surface no consumer uses is removed at the next
  consolidation of the patch series; members of a kept enum, and types that
  appear in a kept signature, stay.
- **No new dependencies.** Every external import of `x/` is already in this
  module's graph, so the directory stays purely additive.

## Downstream patches to existing packages

`x/` needs a handful of changes to OpenTofu's own packages. They are the only
part of this fork an upstream rebase can conflict with, and each is kept to
additions wherever the change allows it.

| Patch | Files | Why | Used by |
| --- | --- | --- | --- |
| configs: Terraform 1.14 action blocks and action_trigger | `internal/configs/{action,config,module,parser_config,resource}.go` | Parse `action` blocks, `lifecycle.action_trigger` (events, actions, on_failure, condition; refused on a data or ephemeral resource, in Terraform's words), and an address-targeted top-level `action_trigger`; an `actions` entry is kept as an expression, since its instance key may be `count.index` or `each.key`, and one referring to anything but an action, `count` or `each` is refused in Terraform's words; an action's provider is a requirement of its module | `x/configs` |
| addrs, lang: the "caller" object | `internal/addrs/{caller,parse_ref}.go`, `internal/lang/{eval,scope}.go` | `caller` inside an action configuration evaluated for an action_trigger | `x/addrs`, `x/lang` |
| plans: action invocations and deferred changes, in memory only | `internal/plans/{action_invocation,changes,changes_src}.go` | Carriers for planned invocations and a change's deferral reason; neither is serialized to a plan file | `x/plans`, `x/jsonplan` |
| jsonplan, jsonconfig: deferred_changes, action_invocations and actions | `internal/command/jsonplan/*`, `internal/command/jsonconfig/config.go` | Render those carriers into the plan document, and list each module's action blocks in its configuration section | `x/jsonplan` |
| configload: read configuration through a provided filesystem | `internal/configs/configload/{loader,module_mgr}.go` | `Config.FS` / `Config.FSCanInstall` | `x/configs` |
| refactoring: the move-statement graph check as its own entry point | `internal/refactoring/move_validate.go` | Report a cyclic `moved` graph where `ApplyMoves` silently declines. `fork/<release>` only; absorbed on `main` | `x/refactoring` |
| states/remote, cloud: a state manager reports its snapshot's version | `internal/states/remote/state.go`, `internal/cloud/state.go` | `SnapshotMeta.TerraformVersion` for the remote-backend family | `x/state` |
| addrs: "turf" implies its built-in provider | `internal/addrs/provider.go` | A `turf_*` type implies `terraform.io/builtin/turf` with no `required_providers` entry, as `terraform_data` implies the `terraform` one | `x/configs`, `x/builtinproviders` |
| tofu: ignore_changes over explicit rules | `internal/tofu/{ignore_changes_downstream,node_resource_abstract_instance}.go` | `ProcessIgnoreChanges` and `TraversalToPath`: the body of `NodeAbstractResource.processIgnoreChanges` over explicit arguments, for a host that plans a resource instance outside a `tofu.Context` | `x/tofu` |
| configs: Turf overlay files | `internal/configs/parser_config_dir.go` | `*.turf.hcl` / `*.turf.json` load as configuration beside the `.tf` files and stay invisible to stock OpenTofu and Terraform; `IsTurfOverlayFile` names the rule | `x/configs` |
| lang: abspath against the scope's base directory | `internal/lang/{functions,scope}.go`, `internal/lang/funcs/filesystem_downstream.go` | `Scope.AbsPathFromBaseDir`: abspath joins a relative path to `BaseDir` as the filesystem functions do, for a host whose working directory is not the configuration's; OpenTofu's own `BaseDir` is `.`, and it leaves the field unset | `x/lang` |
| configs: static paths from the caller | `internal/configs/{config_build,static_evaluator,static_scope,static_paths_downstream}.go` | `StaticModuleCall.WithStaticPaths`: a static evaluation's filesystem functions, `path.cwd` and `path.module` answer from the host, and children inherit them with the root call's `rootPath` and their package-ness | `x/configs` |
| grpcwrap: serve provider functions | `internal/grpcwrap/{provider,provider_functions_downstream}.go`, `internal/plugin/convert/function_downstream.go` | A wrapped provider lists its functions in its schema, answers `GetFunctions` and serves `CallFunction` (each argument decoded with its parameter's type; an argument error keeps its index, any other error goes without one), where upstream's wrapper panics; the built-in `terraform` provider's `provider::terraform::*` functions then reach a host that runs it as a plugin | `x/builtinproviders` |
| plugin/convert: a wrapped provider's diagnostics reach the client | `internal/plugin/convert/{diagnostics,diagnostics_downstream}.go` | `AppendProtoDiag` converts a `tfdiags.Diagnostics`, which `grpcwrap` passes it for every operation and its switch had no case for: each error and warning a wrapped provider raised was dropped, and a refused operation answered with neither a result nor a reason | `x/builtinproviders` |
| getmodules: an oci package address's manifest digest | `internal/getmodules/oci_getter_downstream.go` | `ResolveOCIPackageDigest`: the first half of the `oci` getter's `Get`, the repository reference and the tag or digest resolved to a manifest descriptor, without the fetch. `FetchPackage` reports no digest, and a host that names one package to several processes pins it first | `x/configs` |
| oci: a repository's client follows the selected credentials | `internal/oci/oci_distribution.go`, `internal/command/cliconfig/ociauthconfig/credentials_source_downstream.go` | `GetOCIRepositoryStore` selects the repository's credentials source from the policy at each call, reuses the cached store only while the policy selects the static credentials it was built with, or none (`SameFixedCredentials`), and replaces it otherwise, where upstream keeps the first store for the life of the process. A store whose credentials come from a credential helper is never reused: its client asks the helper again only on a 401, and a registry may answer an expired login with 403. A host that outlives a credentials change (a rotated password, credentials added after an anonymous attempt, an edited Docker-style config file, a helper's new answer) then needs no restart. For `tofu` itself: an ambient Docker-style file edited during a command is followed, and a helper is asked once for each store requested | `x/configs`, `x/providers` |
| getmodules: every package fetcher has its own getters | `internal/getmodules/{getter,installer}.go` | go-getter keeps the current client inside each getter, and upstream's fetchers share one package-level table of them, which a host that installs modules for several configurations at once writes from several goroutines. The table is now made for each fetcher. Nothing changes for `tofu` itself | `x/configs` |
| configs: required_version in Terraform files against a host-set Terraform version | `internal/configs/{diagnostics,required_version_downstream}.go` | `SetHostTerraformVersion`: OpenTofu checks `required_version` in a `.tofu` or `.tofu.json` file against its own version and ignores one in a `.tf` or `.tf.json` file as a constraint on Terraform. A host that set the Terraform version it is compatible with has that second half answered: a constraint that excludes it is "Incompatible module", and the module's other diagnostics are dropped, as for `.tofu`. A prerelease in the constraint is refused in Terraform's words. Each file answers for itself, an override file too, where Terraform lets an override's constraint replace the others. The `.tofu` check, `compatible_with`, overlay and test files are untouched; nothing is set in `tofu` itself, where the constraint stays ignored | `x/configs` |
| builtin/providers/tf: terraform_data's store block | `internal/builtin/providers/tf/resource_data_store_downstream.go` | `NewProviderWithStore`: the built-in provider with Terraform 1.16's `store` block on `terraform_data`. `store.input` is write-only (so it takes an ephemeral value), and apply copies it into `store.output`, or `store.sensitive_output` when `store.sensitive` is set; with `store.version` set the copy is taken again only when it changes, without it whenever `input` differs from what is stored, and `store.replace` makes a new copy replace the instance. The semantics are Terraform's documented and black-box observed behaviour, not its source. A wrapper over the upstream provider: `NewProvider`, and so `tofu` itself, keeps `terraform_data` without the block | `x/builtinproviders` |
| builtin/providers/tf: terraform_remote_state over the wire | `internal/builtin/providers/tf/data_source_state_downstream.go` | `NewProviderForHost`: the provider above with `ReadDataSource` answered, where upstream's panics because core hands the read its state encryption in-process. The resource's address and the host's encryption context arrive in the call's context (`ContextWithRemoteStateMeta`), where `x/builtinproviders` puts what the client sent in the request's `provider_meta`; the backend registry is filled on the first use of the data source, with the host's credentials. An output's deprecation, a mark upstream, does not cross the wire. `NewProvider`, and so `tofu` itself, is unchanged | `x/builtinproviders` |

The series once led with a `go.mod` bump (golang.org/x/* for the go1.27
toolchain, which x/net v0.54.0's http2 did not build under); v1.13.10 and `main`
both carry an x/net that builds, so neither line has it now. The `internal/oci`
move is absorbed on both lines (upstream made it in d04926d326, first released
in v1.13.0, with the same two names). On the `main` line
`ValidateMoveStatementGraph` is absorbed too (added upstream with the same
signature); `fork/<release>` still carries it.

## Maintaining the series

The fork carries one commit per concern, in a fixed order: a `go.mod` bump when
the base needs one, then the patches above, then one commit per `x/` package group in import order
(`addrs` → `configs` → `lang` → `plans`/`objchange` → `state` → `tofu`/`jsonplan`/`jsonstate`
→ `refactoring` → `backend`/`cliconfig`/`providers` → `builtinproviders`). Every
commit builds and vets on its own.

Two lines carry the same series under the same subjects: `fork/<release>` off
the latest patch release of a release branch, and `fork/main` off upstream
`main`. `git range-diff fork/<release>...fork/main` is therefore exactly the
list of main-only adaptations.

- **Rebasing.** Rebase the series onto the new base and resolve each conflict
  or compile break **in the commit that owns it** — amend it, or commit a
  `fixup!` for it and `rebase --autosquash` — never as a trailing commit. Drop a
  patch upstream has absorbed, and record that here.
- **Changing the facade.** Land the change as a `fixup!` of the owning `x/`
  commit, with its test, on both lines.
- **Tags.** A consumable point on a release line is tagged
  `v<upstream-version>-turf.<N>` (Go semver: a release version starts a
  prerelease with a dash), with `N` restarting at 1 when the base moves.
  Consumers pin the tag.
- **Commit text** says "downstream", so the patches read cleanly if proposed
  upstream.
- **Tests.** The fork's own CI does not run on `fork/*` branches. Run
  `go test ./x/...` plus every patched package listed above.

## License

MPL-2.0, per this repository's `LICENSE`. Files under `x/` are original
additions except where a file's header notes adapted code.
