# Terraform provider for Downbeat

Manage [Downbeat](https://downbeat.sh) as code with Terraform or OpenTofu:
checks for your scheduled jobs, the Slack and webhook channels they alert,
and the service accounts and API keys your automation uses.

```hcl
terraform {
  required_providers {
    downbeat = {
      source = "downbeat-hq/downbeat"
    }
  }
}

provider "downbeat" {} # API key from DOWNBEAT_API_KEY

resource "downbeat_channel" "oncall" {
  kind = "slack"
  url  = var.slack_webhook_url
}

resource "downbeat_check" "backup" {
  name          = "nightly backup"
  cron          = "0 3 * * *"
  time_zone     = "Europe/Berlin"
  grace_seconds = 900
  channel_ids   = [downbeat_channel.oncall.id]
}
```

Make an API key under **Settings → Service accounts** in Downbeat: an
`editor` key manages checks and channels, an `admin` key also manages
service accounts and keys.

| Resources | Data sources |
| --- | --- |
| `downbeat_check` | `downbeat_check` (by id or name) |
| `downbeat_channel` (Slack, webhook, ntfy, Pushover) | `downbeat_channel` (incl. Telegram) |
| `downbeat_service_account` | `downbeat_me` |
| `downbeat_api_key` | |
| `downbeat_maintenance_window` | |

Full reference: [docs/](docs/index.md), also shown on the registry.

## Develop

Needs Go (the version in `go.mod`) and Terraform or OpenTofu.

```sh
make test       # unit tests
make testacc    # acceptance tests: real objects on a Downbeat you point it at
make docs       # regenerate docs/ after changing a schema or examples/
```

Acceptance tests need `DOWNBEAT_BASE_URL` and an admin key in
`DOWNBEAT_API_KEY`. They create and destroy their own objects (named
`tf-acc-...`). Never point them at an account you care about.

To try a local build, add a dev override to `~/.terraformrc` (or
`~/.tofurc`):

```hcl
provider_installation {
  dev_overrides {
    "downbeat-hq/downbeat" = "/path/to/terraform-provider-downbeat"
  }
  direct {}
}
```

## Release

Push a tag `vX.Y.Z`. The release workflow builds with GoReleaser, signs the
checksums with the project's GPG key and publishes a GitHub release, which
the Terraform and OpenTofu registries pick up.

## Licence

Apache 2.0, see [LICENSE](LICENSE).
