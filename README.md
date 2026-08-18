# tool

[![CI](https://github.com/bitdlv/tool/actions/workflows/ci.yml/badge.svg)](https://github.com/bitdlv/tool/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-%3E%3D%201.23-blue)](go.mod)

A cross-platform Go CLI for safe MySQL table migration/restore, protobuf gateway route generation, and Swagger 2.0 RBAC synchronization.

跨操作系统的 Go 单二进制工具集：安全迁移/恢复 MySQL 表、从 protobuf 生成 Gateway 路由，以及把 Swagger 2.0 接口同步到通用 RBAC 表。

English | [中文说明](#中文说明)

## Features

- **Native MySQL table migration** — no Bash, `sed`, `mysql`, or `mysqldump` dependency.
- **Backup before replacement** — an existing target is exported before every `DROP TABLE`.
- **Portable streaming backup** — versioned JSONL; every MySQL cell is preserved as `NULL` or base64 bytes.
- **Dry-run by default** — database plans are printed first; writes require explicit `--yes`.
- **Gateway generation** — project-owned `text/template` files keep framework imports and middleware policies outside this repository.
- **Swagger inspection** — deterministic API and flattened response-field manifests from Swagger 2.0 JSON.
- **RBAC synchronization** — project-scoped bulk reads/writes and role binding without N+1 queries.
- **Cross-platform CI** — tested on Linux, macOS, and Windows.
- **Fixed YAML configuration** — database connections and resource paths live in `resources/tool.yaml`; database environment variables and raw DSN flags are intentionally unsupported.
- **Container-ready resources** — mount one directory at `/app/resources` and run the same commands without host-specific scripts.

## Install

```bash
go install github.com/bitdlv/tool/cmd/tool@latest
```

Or build from source:

```bash
git clone https://github.com/bitdlv/tool.git
cd tool
go build -o ./bin/tool ./cmd/tool
./bin/tool --help
```

On Windows, use `go build -o .\bin\tool.exe .\cmd\tool`.

## Command overview

```text
tool gateway generate
tool db migrate
tool db restore
tool db list
tool openapi inspect
tool openapi sync
tool openapi bind-role
```

Run `tool <group> <command> --help` for all flags.

## Fixed resource directory and YAML configuration

The default configuration path is always `resources/tool.yaml`. Create it once from the sanitized example:

```bash
cp resources/tool.example.yaml resources/tool.yaml
chmod 600 resources/tool.yaml # Linux/macOS
```

```yaml
version: 1
resources:
  root: .
  backups: backups
  templates: templates
  openapi: openapi
  generated: generated
databases:
  source:
    dsn: "source_user:change_me@tcp(127.0.0.1:3306)/?charset=utf8mb4&parseTime=false"
  target:
    dsn: "target_user:change_me@tcp(127.0.0.1:3306)/?charset=utf8mb4&parseTime=false"
  rbac:
    dsn: "app_user:change_me@tcp(127.0.0.1:3306)/app?charset=utf8mb4&parseTime=false"
```

All relative resource paths are resolved from the YAML file's directory, not from the shell's current directory. `resources/tool.yaml` and runtime backups are ignored by Git. Use `--config /fixed/path/tool.yaml` only when the installation intentionally uses another fixed directory.

Database commands select a named entry (`source`, `target`, or `rbac`) from YAML. This tool deliberately has no database environment-variable fallback and accepts no raw DSN command-line flag.

## MySQL table migration

Preview one or more mappings (read-only):

```bash
tool db migrate \
  source_app.users:target_app.users \
  source_app.roles:target_app.roles
```

Execute only after reviewing the JSON plan:

```bash
tool db migrate \
  source_app.users:target_app.users \
  --batch-size 500 \
  --yes
```

For each mapping, the command:

1. validates source and target identifiers;
2. exports a lock-consistent source snapshot;
3. exports the original target when the target exists;
4. drops an existing target and executes source-derived `CREATE TABLE`;
5. inserts data in configurable batches.

The target database must already exist. The tool does not create databases, users, grants, triggers, routines, events, or views.

## Backup and restore

Backup files use the suffix `.toolbackup.jsonl`. List and validate headers:

```bash
tool db list
```

Preview a restore to the database/table recorded in the backup:

```bash
tool db restore ./resources/backups/sample.users.20260101T000000Z.source.toolbackup.jsonl
```

Restore to another table after reviewing the plan:

```bash
tool db restore ./resources/backups/sample.users.20260101T000000Z.source.toolbackup.jsonl \
  --target archive.users_2026 \
  --yes
```

Before replacement, an existing restore target is backed up automatically. Backup files contain schema and data and are intentionally readable for portability; they are **not encrypted**. Protect the backup directory and never commit production backups.

## Gateway route generation

The generator reads common protobuf `google.api.http` bindings and renders route groups with `resources/templates/gateway_routes.tpl` by default:

```bash
tool gateway generate \
  --proto ./examples/service.proto \
  --out ./resources/generated/routes.go \
  --no-auth /v1/health
```

Use `--template` only to override the configured template directory for a deliberate one-off run. Pass `--yes` only when overwriting an existing output. The write uses a temporary file before publishing.

Available template data is provided by `github.com/bitdlv/gokit/kit/gwgen`:

- `.NoAuthRoutes`: route entries whose path appears in `--no-auth`;
- `.AuthGroups`: authenticated routes grouped by protobuf service;
- each route exposes `.Entry` and `.Comment`;
- each group exposes `.ServiceName` and `.Routes`.

Current parser scope intentionally matches `gokit/kit/gwgen`: conventional line-oriented `get`, `post`, `put`, `delete`, and `patch` bindings. It is not a complete protobuf descriptor compiler and does not expand `additional_bindings`.

## Swagger inspection

Inspect the configured `resources.openapi` directory by omitting inputs, or pass explicit Swagger files/directories:

```bash
tool openapi inspect
tool openapi inspect ./examples/service.swagger.json
tool openapi inspect ./swagger --out ./resources/generated/api-manifest.json
```

The manifest contains normalized API metadata and flattened response fields. The default response root is `data`; override it with `--body-prefix`.

Supported input is local **Swagger 2.0 JSON**. Remote references and OpenAPI 3 are rejected rather than fetched implicitly.

Recursive response models are flattened safely. When a local definition refers back to a definition already active on the same branch, the manifest emits one terminal field with `type: "recursive"` and a remark naming the referenced definition, then stops that branch. Non-cyclic schemas deeper than 32 levels are rejected with the operation and field path instead of silently producing a partial RBAC manifest.

## RBAC synchronization

RBAC commands use the named `rbac` connection from `resources/tool.yaml` by default. Use `--database another_name` to select another YAML entry; raw DSNs and database environment variables are not accepted.

Preview the project-scoped diff:

```bash
tool openapi sync ./swagger --project sample
```

The preview includes original rows that would be updated or disabled. Apply only after review:

```bash
tool openapi sync ./swagger \
  --project sample \
  --batch-size 500 \
  --yes
```

Bind all active project APIs to a role code:

```bash
tool openapi bind-role --project sample --role-code administrator
tool openapi bind-role --project sample --role-code administrator --yes
```

Default table names can be overridden:

```text
--api-table sys_api
--body-table sys_api_body
--roles-table sys_roles
--role-api-table sys_role_api
```

Required tables, columns, and constraints:

| Table | Required columns | Required key/constraint |
|---|---|---|
| `sys_api` | `id, project, service, service_name, name, method, path, operation_id, status` | primary `id`; unique `(project, method, path)`; index `(project, status)` |
| `sys_api_body` | `id, api_id, kkey, type, remark` | primary `id`; unique `(api_id, kkey)`; FK `api_id -> sys_api.id` |
| `sys_roles` | `id, code` | primary `id`; unique `(code)` |
| `sys_role_api` | `role_id, api_id, enable` | primary/unique `(role_id, api_id)`; FKs to role and API |

The ready-to-review MySQL migrations are:

```text
resources/migrations/rbac/000001_create_rbac_tables.up.sql
resources/migrations/rbac/000001_create_rbac_tables.down.sql
```

They use signed `BIGINT` IDs to match Go `int64`, InnoDB, and `utf8mb4_bin`; the API method column uses `ascii_bin`. The `kkey` column is `VARCHAR(700)`, which keeps the required full-column unique index within the standard InnoDB 3072-byte key limit under `utf8mb4`. Before any RBAC query or write, the CLI validates all persisted values against these column character/byte limits, so behavior does not depend on MySQL `sql_mode`. These files are not executed automatically. Review them and use an authorized DDL account; the down migration drops all four tables and is destructive.

## Safety model

- Database commands are read-only unless `--yes` is present.
- Every destructive target replacement is preceded by a successful export of the original table.
- API synchronization prints original update/disable rows before writing.
- Table names are validated and quoted; arbitrary SQL fragments are rejected.
- Database DSNs are loaded only from named entries in the fixed YAML file and are redacted from connection errors.
- Source/target equality is checked against the live MySQL server identity and case-insensitive table name.
- Backup directories should be access-controlled; JSONL backups are not encrypted.
- DDL is not transactional in MySQL. If a data insert fails after `CREATE TABLE`, restore the automatically generated `before-migrate` or `before-restore` backup.

## Container usage

Build once, then mount the fixed resource directory at `/app/resources`. No database environment variables are used:

```bash
docker build -t bitdlv-tool:local .

# Prepare host resources/tool.yaml first.
docker run --rm \
  -v "$(pwd)/resources:/app/resources" \
  bitdlv-tool:local db list

docker run --rm \
  -v "$(pwd)/resources:/app/resources" \
  bitdlv-tool:local openapi inspect
```

When MySQL runs on the host, use a hostname reachable from the container in YAML (`host.docker.internal` on Docker Desktop). For Linux Engine, use an explicit Docker network or `--add-host=host.docker.internal:host-gateway`. Never bake a real `tool.yaml` into the image.

## Development

```bash
gofmt -w cmd internal
go test ./...
go vet ./...
go build ./cmd/tool
```

Cross-compile:

```bash
GOOS=linux GOARCH=amd64 go build -o dist/tool-linux-amd64 ./cmd/tool
GOOS=darwin GOARCH=amd64 go build -o dist/tool-darwin-amd64 ./cmd/tool
GOOS=windows GOARCH=amd64 go build -o dist/tool-windows-amd64.exe ./cmd/tool
```

MySQL write commands are covered by unit tests with a SQL mock. Run destructive integration tests only against disposable databases you own.

## Project layout

```text
cmd/tool/             CLI entry point
internal/backup/      streaming JSONL export and restore
internal/cli/         Cobra commands and safety UX
internal/config/      strict YAML loading and fixed resource-path resolution
internal/dbops/       migration planning and orchestration
internal/mysqlutil/   connection, identifier validation and quoting
internal/openapi/     Swagger 2.0 scanning and parsing
internal/rbac/        bulk API synchronization and role binding
internal/safety/      mutation gate
resources/            fixed YAML config, backups, templates, OpenAPI and generated files
examples/             sanitized gateway and Swagger examples
```

## License

MIT — see [LICENSE](LICENSE).

---

## 中文说明

`tool` 将多个容易散落在项目脚本和集成测试中的维护能力整理成一个可跨平台分发的 Go CLI。Linux、macOS、Windows 使用同一套参数与备份格式，不依赖 Bash、`sed`、MySQL 命令行客户端。

### 核心能力

1. **MySQL 表迁移**：支持 `源库.源表:目标库.目标表` 批量映射；先快照源表，再备份已有目标表，最后重建并批量导入。
2. **表恢复**：读取版本化 JSONL 备份；可恢复原表，也可通过 `--target` 恢复到新表。
3. **Gateway 路由生成**：从 proto HTTP binding 提取路由，通过业务项目自己的模板生成代码，不把项目 import 或鉴权 Header 固化到公共工具。
4. **Swagger 检查**：扫描 Swagger 2.0 JSON，输出接口清单与扁平化响应字段。
5. **RBAC 同步**：按 `project` 管理接口，批量新增/更新、禁用已移除接口，并可按角色 code 批量绑定；无循环查询。

Swagger 响应模型支持递归引用保护：同一展开分支再次遇到已访问 definition 时，输出一个 `type=recursive` 的终止字段并停止该分支；非循环结构超过 32 层时直接报错并给出字段路径，避免静默生成不完整的 RBAC 字段。RBAC 四张必要表的建表/回滚脚本位于 `resources/migrations/rbac/`，执行前必须使用有 DDL 权限的账号人工复核；回滚脚本会删除表及数据。

### 安全约束

- 所有数据库写操作默认只输出预览，必须显式增加 `--yes`。
- `DROP TABLE` 前必须成功备份原目标表；控制台会输出备份路径和原始行数。
- UPDATE/禁用接口前，预览 JSON 会包含原始记录，便于人工留档和复核。
- 数据库连接仅从固定的 `resources/tool.yaml` 中按名称读取；不支持数据库环境变量和 DSN 命令行参数，避免切换终端/容器时误连。
- 示例只使用 `127.0.0.1` 和占位账号，不包含真实主机、密码、内部域名、个人目录或业务代号。
- 备份文件未加密，禁止提交到 Git；默认 `.gitignore` 已排除。

### 快速开始

```bash
go build -o ./bin/tool ./cmd/tool
cp resources/tool.example.yaml resources/tool.yaml
# 编辑 resources/tool.yaml，替换占位连接并确认固定资源目录
chmod 600 resources/tool.yaml
./bin/tool --help

# 只读预览表迁移
./bin/tool db migrate source_app.users:target_app.users

# 确认备份目录和目标后执行
./bin/tool db migrate source_app.users:target_app.users --yes

# 查看 Swagger 清单
./bin/tool openapi inspect ./examples/service.swagger.json

# 只读预览 RBAC 同步
./bin/tool openapi sync ./swagger --project sample

# 确认原数据与变更计划后执行
./bin/tool openapi sync ./swagger --project sample --yes
```

容器运行时将同一个资源目录挂载到固定位置，不传数据库环境变量：

```bash
docker build -t bitdlv-tool:local .
docker run --rm -v "$(pwd)/resources:/app/resources" bitdlv-tool:local openapi inspect
```

更多参数、表结构要求、恢复流程和限制见上方英文文档；所有命令也可通过 `--help` 查看。
