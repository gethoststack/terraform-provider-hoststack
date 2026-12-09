# One of your own machines, enrolled with the HostStack agent.
data "hoststack_machine" "office" {
  name = "office-server"
}
