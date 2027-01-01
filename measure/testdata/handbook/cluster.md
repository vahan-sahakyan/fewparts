Use when the person asks about the Kubernetes cluster at home: its nodes, its ports, and how to start, stop or reach it.
True on 2026-12-28.

+ There is one Kubernetes cluster here, a k3d cluster with the name lab: one server and two agents, all of them containers in Docker.
- It doesn't start by itself after a reboot. `k3d cluster start lab` starts it, and it needs about a minute.
- `k3d cluster stop lab` stops it and keeps everything. `k3d cluster delete lab` takes all volumes with it, so never without a copy, see backups.
- Port 8088 of the server leads to port 80 of the cluster.
- Only ani can use it. The user lab is not in the group docker.
