resource "downbeat_service_account" "ci" {
  name = "github actions"
  role = "editor"
}
