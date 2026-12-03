package deployment

import (
	"os"
	"path/filepath"

	"maps"
	"strings"
	"victoria/internal/configfile"
)

func (b bundle) storefrontProbe(services object) error {
	if _, err := os.Stat(filepath.Join(b.root, SharedStorefrontCompose)); os.IsNotExist(err) {
		if err = b.legacyStorefront(services); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	module := func() object {
		return object{"prober": "http", "timeout": "8s", "http": object{
			"method": "GET", "fail_if_not_ssl": true, "preferred_ip_protocol": "ip4",
		}}
	}
	app := module()
	app["http"].(object)["fail_if_body_not_matches_regexp"] = []string{`"cart"\s*:`}
	if err := configfile.JSON(filepath.Join(b.stage, "central/blackbox-storefront.yml"), object{
		"modules": object{"storefront": module(), "magento": app},
	}, 0644); err != nil {
		return err
	}
	targets := storefrontTargets(b.Hostname)
	target := func(url, module string) object {
		return object{"targets": []string{url}, "labels": object{"__param_module": module}}
	}
	return b.json("central/scrape-storefront.yml", object{
		"global": object{"scrape_interval": "15s", "scrape_timeout": "10s", "external_labels": object{"project": b.Slug, "environment": b.Environment}},
		"scrape_configs": []object{{
			"job_name": "observability-storefront", "metrics_path": "/probe",
			"static_configs": []object{target(targets[0], "storefront"), target(targets[1], "magento")},
			"relabel_configs": []object{
				{"source_labels": []string{"__address__"}, "target_label": "__param_target"},
				{"source_labels": []string{"__param_target"}, "target_label": "instance"},
				{"replacement": boundedName("storefront-probe-"+b.Slug, 63) + ":9115", "target_label": "__address__"},
			},
		}},
	})
}

func (b bundle) legacyStorefront(services object) error {
	box, err := b.service("blackbox")
	if err != nil {
		return err
	}
	forwarder, err := b.service("vmagent")
	if err != nil {
		return err
	}
	box, forwarder = maps.Clone(box), maps.Clone(forwarder)
	slug := boundedName("storefront-probe-"+b.Slug, 63)
	box["networks"] = []string{"backend"}
	box["volumes"] = []string{b.relative + "/central/blackbox-storefront.yml:/etc/blackbox/config.yml:ro"}
	services[slug] = box
	forwarder["networks"] = []string{"backend"}
	forwarder["user"] = "0:0"
	forwarder["command"] = []string{
		"-promscrape.config=/etc/vmagent/scrape.yml",
		"-remoteWrite.url=http://vmauth:8427/prometheus/api/v1/write",
		"-remoteWrite.bearerTokenFile=/run/secrets/write-token",
		"-remoteWrite.disableOnDiskQueue", "-memory.allowedBytes=32MiB",
	}
	forwarder["volumes"] = []string{
		b.relative + "/central/scrape-storefront.yml:/etc/vmagent/scrape.yml:ro",
		b.relative + "/central/storefront-write-token:/run/secrets/write-token:ro",
	}
	forwarder["mem_limit"] = "96m"
	services[boundedName("storefront-vmagent-"+b.Slug, 63)] = forwarder
	return b.file("central/storefront-write-token", b.value("ingest_token"), 0600)
}

func storefrontTargets(hostname string) []string {
	origin := "https://" + strings.TrimSuffix(hostname, ".")
	return []string{origin + "/", origin + "/customer/section/load/?sections=cart"}
}
