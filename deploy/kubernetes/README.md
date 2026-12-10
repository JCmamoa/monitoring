# Kubernetes deployment

These manifests deploy the API and worker separately and assume externally
managed PostgreSQL and RabbitMQ services. They do not provision database or
broker storage. Configure the image path and namespace for your registry and
cluster before applying.

## Prerequisites

- Kubernetes 1.28+ with Metrics Server for CPU-based HPAs.
- Reachable PostgreSQL and RabbitMQ endpoints and a database created for the
  platform.
- A secret manager or pre-created `dividend-platform-secrets` Secret containing
  `DATABASE_URL`, `AMQP_URL`, `API_KEY`, `PGHOST`, `PGPORT`, `PGUSER`,
  `PGPASSWORD`, and `PGDATABASE`.
- Prometheus Operator only if applying the optional `ServiceMonitor`.

Do not commit a Secret manifest or production credentials. Prefer External
Secrets, Secrets Store CSI Driver, or the platform's managed secret integration.

## One-time setup and rollout

```sh
kubectl apply -f platform.yaml
kubectl create configmap dividend-platform-migrations \
  --from-file=../../migrations/ \
  --dry-run=client -o yaml | kubectl apply -f -
```

Apply database migrations as a reviewed release step before the app rollout:

```sh
kubectl delete job dividend-platform-migrations --ignore-not-found
kubectl apply -f migrations-job.yaml
kubectl wait --for=condition=complete job/dividend-platform-migrations --timeout=120s
```

Set the `image` fields in `platform.yaml` to the immutable image tag or digest
published by CI. Apply the application manifests after successful migrations.
For managed clusters, configure ingress, network policies, TLS, backups,
PostgreSQL connection limits, RabbitMQ HA, and secret rotation before exposing
the API.

The worker HPA uses CPU as a starter signal; production scaling should also use
queue depth/age through an external/custom metrics adapter and must respect
database connection capacity. `servicemonitor.yaml` is optional and requires
the Prometheus Operator CRD.
