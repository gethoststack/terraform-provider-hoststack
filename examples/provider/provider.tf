terraform {
  required_providers {
    hoststack = {
      source  = "gethoststack/hoststack"
      version = "~> 1.0"
    }
  }
}

# Credentials come from the environment:
#   export HOSTSTACK_API_KEY=hs_live_...
provider "hoststack" {}
