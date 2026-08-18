# Fixed resource directory

The CLI uses `resources/tool.yaml` by default. Copy `tool.example.yaml` to
`tool.yaml`, replace every placeholder DSN, and restrict the file permissions.
Relative paths in the YAML are resolved from this directory, not from the
caller's current working directory.

Runtime layout:

```text
resources/
  tool.yaml                 # local secret config; ignored by Git
  backups/                  # streaming MySQL backups
  migrations/rbac/          # reviewed RBAC up/down DDL migrations
  templates/                # gateway templates
  openapi/                  # Swagger 2.0 JSON inputs
  generated/                # generated manifests/routes
```

Container runs mount this directory at `/app/resources`.
