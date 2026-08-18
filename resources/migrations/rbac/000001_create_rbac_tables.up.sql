-- RBAC tables required by `tool openapi sync` and `tool openapi bind-role`.
-- Review this migration and execute it with an authorized DDL account only.

CREATE TABLE `sys_api` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `project` VARCHAR(128) NOT NULL,
  `service` VARCHAR(191) NOT NULL DEFAULT '',
  `service_name` VARCHAR(255) NOT NULL DEFAULT '',
  `name` VARCHAR(255) NOT NULL DEFAULT '',
  `method` VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `path` VARCHAR(512) NOT NULL,
  `operation_id` VARCHAR(255) NOT NULL DEFAULT '',
  `status` TINYINT UNSIGNED NOT NULL DEFAULT 1,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_sys_api_project_method_path` (`project`, `method`, `path`),
  KEY `idx_sys_api_project_status` (`project`, `status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE `sys_api_body` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `api_id` BIGINT NOT NULL,
  `kkey` VARCHAR(700) NOT NULL,
  `type` VARCHAR(32) NOT NULL DEFAULT '',
  `remark` TEXT NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_sys_api_body_api_key` (`api_id`, `kkey`),
  CONSTRAINT `fk_sys_api_body_api`
    FOREIGN KEY (`api_id`) REFERENCES `sys_api` (`id`)
    ON UPDATE RESTRICT ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE `sys_roles` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `code` VARCHAR(128) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_sys_roles_code` (`code`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE `sys_role_api` (
  `role_id` BIGINT NOT NULL,
  `api_id` BIGINT NOT NULL,
  `enable` TINYINT UNSIGNED NOT NULL DEFAULT 1,
  PRIMARY KEY (`role_id`, `api_id`),
  KEY `idx_sys_role_api_api` (`api_id`),
  CONSTRAINT `fk_sys_role_api_role`
    FOREIGN KEY (`role_id`) REFERENCES `sys_roles` (`id`)
    ON UPDATE RESTRICT ON DELETE CASCADE,
  CONSTRAINT `fk_sys_role_api_api`
    FOREIGN KEY (`api_id`) REFERENCES `sys_api` (`id`)
    ON UPDATE RESTRICT ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
