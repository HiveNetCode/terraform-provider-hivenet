## 0.1.1 (Unreleased)

ENHANCEMENTS:

* `hivenet_instance`: a create that ends in the new `FAILED` status fails right away instead of waiting until its timeout. The instance is tainted, so the next apply replaces it

BUG FIXES:

* `hivenet_instance`: `location` reads the API's new `location` field, so it stays the datacenter name (e.g. `france-2`) when the API's `region` becomes a region code
* `hivenet_instance`: a start refused for lack of capacity no longer reports the instance as terminated
* `hivenet_instance`: an interrupted wait, e.g. Ctrl-C during create, reports "cancelled" instead of a timeout
* Quickstart: skips $0 internal presets when picking the cheapest one

## 0.1.0 (December 8, 2026)

FEATURES:

* **Provider configuration:** `token` and `endpoint`, or the `HIVENET_TOKEN` and `HIVENET_ENDPOINT` environment variables
* **New Data Source:** `hivenet_regions`
* **New Data Source:** `hivenet_presets`
* **New Data Source:** `hivenet_images`
* **New Data Source:** `hivenet_instance`
* **New Resource:** `hivenet_ssh_key`: register, import and delete SSH public keys
* **New Resource:** `hivenet_instance`: create from a preset and image, or import an existing instance; set `power_state`, destroy. Every other change replaces the instance
