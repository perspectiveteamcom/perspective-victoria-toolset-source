package docs

import "embed"

// Agent contains the operator guides copied into generated agent bundles.
//
//go:embed confluence/devops/project-installation/project-uninstallation.md confluence/devops/project-instance/mysql-monitoring.md
var Agent embed.FS
