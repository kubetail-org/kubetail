# Manifests

Workloads to apply by hand to a dev cluster, to exercise Kubetail against cases `tilt up` does not deploy.

- `log-ordering.yaml`: log lines whose order can be checked by eye across container restarts and pod replacements you cause by hand. See below.
- `monitor-alerts.yaml`: workloads that trip the desktop monitor's pod signals. Its header comment says how to use it.
- `multi-container.yaml`, `statefulset-example.yaml`: a Deployment with several containers, and a StatefulSet.

## log-ordering.yaml

A Deployment, `manual`, of 3 pods whose log lines can be checked for order by eye across container restarts and pod replacements. Nothing changes it but you.

Apply it, watch its pods, and delete it when done:

```sh
kubectl apply -f hack/manifests/log-ordering.yaml
kubectl get pods -n kubetail-log-ordering -w
kubectl delete -f hack/manifests/log-ordering.yaml
```

Open the namespace `kubetail-log-ordering` in Kubetail and follow each pod's lines. Lines carry no pod name: Kubetail shows which pod each came from.

### What it runs

Each container prints a line twice a second:

```
<container> restart=<restarts> seq=<counter>
main restart=2 seq=000123
```

- The first word is the name of the container that printed the line, `init` or `main`.
- `seq` starts at 1 each time the container starts.
- `restart` counts the container's restarts in its pod, starting at 0. It is kept in an emptyDir, so a new pod starts again at 0.

The init container logs for 10 seconds, then the main container starts. It runs once per pod: a restart of the main container does not run it again.

A restarted container goes through CrashLoopBackOff. The delay starts at 10 seconds and doubles up to 5 minutes, and resets after the container runs for 10 minutes.

### Acting by hand

Each command acts on one pod. List the pods to pick one:

```sh
kubectl get pods -n kubetail-log-ordering
```

Restart a pod's main container. The script exits on `TERM` and the kubelet starts it again:

```sh
kubectl exec -n kubetail-log-ordering <pod> -- kill 1
```

Replace a pod. The Deployment starts a new one, at `restart=0`, and its init container runs:

```sh
kubectl delete pod -n kubetail-log-ordering <pod>
```

Stop a pod's init container early, while it runs. It exits 0, which counts as done, not as a restart:

```sh
kubectl exec -n kubetail-log-ordering <pod> -c init -- kill 1
```

To replace all 3 pods, one at a time:

```sh
kubectl rollout restart -n kubetail-log-ordering deployment/manual
```

### What to check

Each container's lines should read in counter order:

- A gap in `seq` is a lost line, and a repeat is a duplicated one.
- A container restart shows as `restart` going up by one and `seq` starting again at `000001`.
- A replaced pod's lines stop, and its successor's start at `init restart=0 seq=000001`. During a rollout the old and new pods' lines interleave.
- The init container's lines come before the main container's first line, and stay put when the main container restarts.
