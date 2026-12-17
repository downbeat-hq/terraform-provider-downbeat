# Hold back alerts from the backup jobs during a database upgrade.
resource "downbeat_maintenance_window" "db_upgrade" {
  name      = "Postgres 18 upgrade"
  starts_at = "2027-01-10T02:00:00+01:00"
  ends_at   = "2027-01-10T04:00:00+01:00"
  check_ids = [downbeat_check.backup.id, downbeat_check.replica_lag.id]
}

# Or silence every check, including ones made later.
resource "downbeat_maintenance_window" "freeze" {
  name       = "Datacenter move"
  starts_at  = "2027-02-01T00:00:00Z"
  ends_at    = "2027-02-02T00:00:00Z"
  all_checks = true
}
