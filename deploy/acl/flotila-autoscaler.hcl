# Workload-identity policy for the Nomad Autoscaler (job flotila-autoscaler
# in flotila-system): reads the scaling policies of app jobs, their
# allocations' CPU and memory (nomad-apm), and scales them.
namespace "default" {
  capabilities = ["list-jobs", "read-job", "read-job-scaling", "scale-job", "list-scaling-policies", "read-scaling-policy"]
}

node {
  policy = "read"
}
