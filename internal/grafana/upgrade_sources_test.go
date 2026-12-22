package grafana

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	"victoria/internal/configfile"
)

func TestUpgradeDatasourceIntegerFields(t *testing.T) {
	tests := map[string]string{
		"legacy JSON": `{"apiVersion":1,"datasources":[{"orgId":1,"version":2,"jsonData":{"value":"1"}}],"deleteDatasources":[{"orgId":1}]}`,
		"quoted YAML": "apiVersion: \"1\"\ndatasources:\n  - orgId: \"1\"\n    version: \"2\"\n    jsonData:\n      value: \"1\"\ndeleteDatasources:\n  - orgId: \"1\"\n",
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			u := upgrade{root: root, backup: filepath.Join(root, "backup")}
			path := filepath.Join(root, "example.yml")
			if err := os.WriteFile(path, []byte(input), 0644); err != nil {
				t.Fatal(err)
			}
			if err := u.source(path); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var provisioned struct {
				APIVersion  int64 `yaml:"apiVersion"`
				Datasources []struct {
					OrgID    int64          `yaml:"orgId"`
					Version  int            `yaml:"version"`
					JSONData map[string]any `yaml:"jsonData"`
				}
				DeleteDatasources []struct {
					OrgID int64 `yaml:"orgId"`
				} `yaml:"deleteDatasources"`
			}
			if err := yaml.Unmarshal(data, &provisioned); err != nil {
				t.Fatal(err)
			}
			if provisioned.APIVersion != 1 || len(provisioned.Datasources) != 1 ||
				provisioned.Datasources[0].OrgID != 1 || provisioned.Datasources[0].Version != 2 ||
				provisioned.Datasources[0].JSONData["value"] != "1" ||
				len(provisioned.DeleteDatasources) != 1 || provisioned.DeleteDatasources[0].OrgID != 1 {
				t.Fatalf("unexpected provisioning document: %s", data)
			}
		})
	}
}

func TestUpgradeDashboardKeepsJSONNumbers(t *testing.T) {
	root := t.TempDir()
	u := upgrade{root: root, backup: filepath.Join(root, "backup")}
	path := filepath.Join(root, "dashboard.json")
	const input = `{"uid":"shop-overview","schemaVersion":41,"threshold":9007199254740993}`
	if err := os.WriteFile(path, []byte(input), 0644); err != nil {
		t.Fatal(err)
	}
	if err := u.dashboard(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		SchemaVersion int   `json:"schemaVersion"`
		Threshold     int64 `json:"threshold"`
	}
	if err := json.Unmarshal(data, &dashboard); err != nil {
		t.Fatal(err)
	}
	if dashboard.SchemaVersion != 41 || dashboard.Threshold != 9007199254740993 {
		t.Fatalf("unexpected dashboard: %s", data)
	}
}

func TestUpgradeRepairsLegacyDashboardFromBackup(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "overview.json")
	upgrades := filepath.Join(root, ".local", "upgrades")
	u := upgrade{root: root, backup: filepath.Join(upgrades, "jaeger-20261222T030000Z")}
	original := filepath.Join(upgrades, "jaeger-20261222T010000Z", "overview.json")
	later := filepath.Join(upgrades, "jaeger-20261222T020000Z", "overview.json")
	if err := configfile.Write(original, []byte(`{"uid":"shop-overview","schemaVersion":41,"panels":[{"threshold":9007199254740993,"label":"1"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	const broken = "uid: shop-overview\nschemaVersion: \"41\"\ntitle: Updated\npanels:\n  - threshold: \"9007199254740993\"\n    label: \"1\"\n"
	for _, file := range []string{later, path} {
		if err := configfile.Write(file, []byte(broken), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.dashboard(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		SchemaVersion int `json:"schemaVersion"`
		Title         string
		Panels        []struct {
			Threshold int64
			Label     string
		}
	}
	if err := json.Unmarshal(data, &dashboard); err != nil {
		t.Fatal(err)
	}
	if dashboard.SchemaVersion != 41 || dashboard.Title != "Updated" || len(dashboard.Panels) != 1 ||
		dashboard.Panels[0].Threshold != 9007199254740993 || dashboard.Panels[0].Label != "1" {
		t.Fatalf("unexpected recovered dashboard: %s", data)
	}
}
