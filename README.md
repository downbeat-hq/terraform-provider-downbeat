# Terraform provider for Downbeat

Manage [Downbeat](https://downbeat.sh) as code with Terraform or OpenTofu:
checks for your scheduled jobs, the channels they alert, maintenance windows,
status pages, the people in your account, and the service accounts and API
keys your automation uses. Only the plan and payments stay in the interface.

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
`editor` key manages checks, channels, maintenance windows and status pages,
an `admin` key also manages people, service accounts, keys and the account's
name.

| Resources | Data sources |
| --- | --- |
| `downbeat_check` | `downbeat_check` (by id or name) |
| `downbeat_channel` (Slack, webhook, ntfy, Pushover) | `downbeat_channel` (incl. Telegram) |
| `downbeat_service_account` | `downbeat_me` |
| `downbeat_api_key` | `downbeat_cluster` (by id or name) |
| `downbeat_maintenance_window` | |
| `downbeat_status_page` | |
| `downbeat_member` | |
| `downbeat_alert_email` (run details in alerts by email) | |
| `downbeat_account` (its name) | |

`downbeat_member` acts on a real person's access: destroying it removes them
from the account. Read [its page](docs/resources/member.md) first.

Full reference: [docs/](docs/index.md), also shown on the registry.

## Develop

Needs Go (the version in `go.mod`) and Terraform or OpenTofu.

```sh
make test       # unit tests
make testacc    # acceptance tests: real objects on a Downbeat you point it at
make docs       # regenerate docs/ after changing a schema or examples/
make api        # fetch the API's public description again, for the test below
```

Acceptance tests need `DOWNBEAT_BASE_URL` and an admin key in
`DOWNBEAT_API_KEY`. They create and destroy their own objects (named
`tf-acc-...`). Never point them at an account you care about. Those for
`downbeat_member`, `downbeat_alert_email` and `downbeat_account` send emails,
remove people or rename the account, so they run only against a Downbeat on
your own machine, and are skipped for any other address.

`TestProviderCoversAPI` compares the provider with
`api/openapi.json`, a copy of the
[API's description](https://api.downbeat.sh/api/v1/openapi.json). It fails
when the API has an operation or a field that the provider neither uses nor
lists with a reason in `parity_test.go`.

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
