data "downbeat_cluster" "prod" {
  name = "prod"
}

# CronJobs that nobody watches, and why.
output "unwatched_cronjobs" {
  value = flatten([
    for agent in data.downbeat_cluster.prod.agents : [
      for job in agent.skipped : "${job.namespace}/${job.name}: ${job.reason}"
    ]
  ])
}
