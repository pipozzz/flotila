datacenter       = "dc1"
data_dir         = "/opt/consul/data"
server           = true
bootstrap_expect = 3
bind_addr        = "{{ GetPrivateIP }}"
client_addr      = "0.0.0.0"
retry_join       = ["10.77.0.11", "10.77.0.12", "10.77.0.13"]
ui_config { enabled = true }
