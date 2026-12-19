# netconsole

Receives kernel netconsole UDP from hosts that import
`modules/services/netconsole.nix` (talos), so the last kernel messages before a
hang or panic are kept off the host. Vector prints each message on stdout,
appends it to `/var/log/netconsole/<sender>/<UTC date>.log` on the PVC, and
sends it to VictoriaLogs (`manifests/victorialogs/`). The sender is the
hostname the module tags each message with.

Senders are admitted by source address in `network-policy.yaml`; a new host
needs its static IPv6 there as well as the module import.

## VictoriaLogs

Each message is a record in the stream `{source="netconsole", host="<sender>"}`
with fields `seq`, `level` (0-7), `uptime_s` (seconds since boot) and the
kernel's text as the message (`configmap.yaml`).

Vector authenticates as `spiffe://home.garvey.sh/ns/netconsole/sa/netconsole`
(`service-account.yaml`), which is on the allowed list in
`manifests/victorialogs/caddy-configmap.yaml`. spiffe-helper, a native sidecar,
keeps the JWT-SVID (audience `logs.home.garvey.sh`) in
`/run/spiffe/jwt_svid.token` (`spiffe-helper-configmap.yaml`). Vector reads the
token only when it loads its config, so `/run/spiffe` is also given to it as a
config directory: `--watch-config` reloads Vector each time the token is
renewed. When VictoriaLogs is unreachable, records wait in a 256 MiB disk
buffer on the pod's `emptyDir` (it survives a container restart, not a new
pod); once that is full the newest are dropped, so the stdout and file outputs
never wait on VictoriaLogs.

## Apply

```sh
kubectl apply -f manifests/netconsole/namespace.yaml
kubectl apply -f manifests/netconsole/
kubectl -n netconsole rollout status deploy/netconsole
```

The Deployment is `Recreate`, so messages sent during the rollout are lost.
The netconsole identity must be on VictoriaLogs' allowed list first
(`kubectl apply -f manifests/victorialogs/caddy-configmap.yaml`; its reload
container picks it up within a minute or two). Until then Caddy answers 403
and the records stay in the buffer.

## Read

In VictoriaLogs: `https://logs.home.garvey.sh/select/vmui/`, query
`{source="netconsole"}` or `{source="netconsole", host="talos"}`.

On the receiver:

```sh
kubectl -n netconsole logs deploy/netconsole -c vector -f
```

The image is distroless (no shell, no tar), so read the files from an
ephemeral container that shares the pod's process namespace (it runs as the
pod's user, so it can read them):

```sh
kubectl -n netconsole debug -it "$(kubectl -n netconsole get pod -l app=netconsole -o name)" --image=docker.io/library/busybox:1.37 --target=vector -- \
  sh -c 'ls -R /proc/1/root/var/log/netconsole'
```

## Test

On the sender: `echo "netconsole test" | sudo tee /dev/kmsg`. The line should
show in `kubectl logs` and, within a few seconds, in VictoriaLogs. Sending
errors (401, 403, unreachable) appear as `Retrying after error` warnings in
the vector container's log.
