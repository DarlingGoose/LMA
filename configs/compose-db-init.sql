-- Local Compose only. The application owns the lma database created by MariaDB.
-- It also needs to create and migrate its two library databases on first boot.
GRANT CREATE ON *.* TO 'lma'@'%';
GRANT ALL PRIVILEGES ON lma_rbac.* TO 'lma'@'%';
GRANT ALL PRIVILEGES ON lma_oauth.* TO 'lma'@'%';
