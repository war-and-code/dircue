# Ecosystem budgets

Declaration and lockfile readers share their respective budgets across ecosystems by default. Setting a positive limit for either reader gives each supported family its own pool for that reader. Unspecified limits take their default values in each pool. This can increase total work on a mixed tree. Registry selection always has independent pools.

| Limit | Default | Maximum | Analysis flag |
| --- | ---: | ---: | --- |
| Declaration documents | 4,096 | 16,384 | `--declarations-per-ecosystem` |
| Declaration input | 64 MiB | 256 MiB | `--declaration-input-bytes` |
| Registry configurations | 512 | 4,096 | `--registry-configurations-per-ecosystem` |
| Lockfiles | 256 | 4,096 | `--lockfiles-per-ecosystem` |
| Bytes per lockfile | 1 MiB | 32 MiB | `--lockfile-bytes` |
| Lockfile input | 16 MiB | 128 MiB | `--lockfile-input-bytes` |

Analysis byte flags take integer bytes. For example, allow 8 MiB per lockfile and 64 MiB of input each for npm and NuGet. The second command configures manifest and registry limits independently of lockfiles.

```sh
dircue analyze lockfiles --lockfile-bytes 8388608 --lockfile-input-bytes 67108864 --json .
dircue map --set declarations.documents=8192 --set registries.max_configurations=128 --json .
```

| Map setting | Go field on `dircuemap.Options` |
| --- | --- |
| `declarations.documents` | `DeclarationMaxDocuments` |
| `declarations.input_bytes` | `DeclarationMaxInputBytes` |
| `registries.max_configurations` | `RegistryMaxConfigurations` |

In forest mode these settings apply independently within each discovered root and the residual scan. Explicit registry selection enables that reader in the residual scan. Resolution adapters have [separate limits](MAP.md).

Read coverage and omissions alongside the configured limits. A limit can omit a document from one family while another family still has capacity. Map coverage reasons identify the affected ecosystem and budget. Inventory, retained output and parser bounds still apply. NuGet registry ancestry retains up to 63 candidates per configuration and 32,768 overall.

Lockfile input includes the NuGet project and import files used for static association. When a read fails without a reliable extent, the reader reserves the requested allowance. Reported input can therefore exceed the successfully parsed bytes. All analysis remains offline.
