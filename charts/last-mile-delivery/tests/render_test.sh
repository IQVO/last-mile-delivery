#!/usr/bin/env bash
# Chart render assertions for last-mile-delivery: Postgres and Kafka are the
# only runtime, so the mandatory configuration has no silent default, no *_MODE
# is ever rendered, the env cmd/api reads is the env the chart renders, and the
# pod is hardened with room to shut down.
# Run: bash charts/last-mile-delivery/tests/render_test.sh   (needs helm)
set -euo pipefail

chart_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo_dir="$(cd "$chart_dir/../.." && pwd)"
release=last-mile-delivery
# Dummy values, no password: the chart refuses to render without a database
# source, Kafka brokers and the three consumer groups. None is ever dialled.
groups=(linehaulConsumerGroup:last-mile-delivery-linehaul
  nodeTopologyConsumerGroup:last-mile-delivery-node-topology
  shippingConsumerGroup:last-mile-delivery-shipping customerOrderingConsumerGroup:last-mile-delivery-customer-ordering)
base=(--set database.url=postgres://u@example.invalid:5432/db
  --set kafka.brokers=kafka.example.invalid:9092)
for g in "${groups[@]}"; do base+=(--set "config.${g%%:*}=${g#*:}"); done
# Every optional value set, so every env var the binary can read is rendered.
everything=(--set config.outboxRelayInterval=2s --set config.outboxMaxAttempts=5
  --set config.shutdownDrainDelay=7s --set config.logLevel=debug --set config.httpAddr=:9090
  --set autoscaling.api.enabled=true --set ingress.enabled=true --set gatewayApi.enabled=true)

fail() { echo "FAIL: $*" >&2; exit 1; }
env_value() { # env_value <rendered> <NAME>
  grep -A1 "name: $2\$" <<<"$1" | grep -m1 'value:' | sed -E 's/.*value: "?//; s/"$//'
}

configmap="$(helm template "$release" "$chart_dir" "${base[@]}" --show-only templates/configmap.yaml)"
api_deployment="$(helm template "$release" "$chart_dir" "${base[@]}" --show-only templates/deployment.yaml)"
configmap_name="$(awk '/^  name:/ {print $2; exit}' <<<"$configmap")"
[[ -n "$configmap_name" ]] || fail "could not read the ConfigMap name"

# envFrom: the api Deployment mounts the chart ConfigMap.
grep -A3 'envFrom:' <<<"$api_deployment" | grep -q 'configMapRef:' \
  || fail "api Deployment does not mount the ConfigMap via envFrom"
grep -A3 'envFrom:' <<<"$api_deployment" | grep -q "name: $configmap_name" \
  || fail "api Deployment envFrom does not reference ConfigMap $configmap_name"

# Chart vs binary: every env var cmd/api reads is rendered into the Deployment
# when every optional value is set. The names come from the binary's own
# literals: os.Getenv("X"), getenv("X", ...), env("X") and the const
# <name>Env = "X" the consumer groups are declared with.
binary_env() {
  local f
  {
    for f in "$repo_dir"/cmd/api/*.go; do
      [[ "$f" == *_test.go ]] && continue
      grep -hoE '(Getenv|getenv|env)\("[A-Z][A-Z0-9_]*"' "$f" || true
      grep -hoE '[A-Za-z]+Env += *"[A-Z][A-Z0-9_]*"' "$f" || true
    done
  } | sed -E 's/.*"([A-Z][A-Z0-9_]*)".*/\1/' | sort -u
}
# shellcheck disable=SC2207
api_vars=($(binary_env))
(( ${#api_vars[@]} >= 10 )) || fail "found only ${#api_vars[@]} env literals in cmd/api; the scan is looking in the wrong place"
rendered_all="$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}" --show-only templates/deployment.yaml)"
for var in "${api_vars[@]}"; do
  grep -q "name: $var\$" <<<"$rendered_all" || fail "the api Deployment does not render $var, which cmd/api reads"
done
# Every key the ConfigMap renders is a variable cmd/api reads (no dead keys).
full_configmap="$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}" --show-only templates/configmap.yaml)"
while read -r key; do
  [[ " ${api_vars[*]} " == *" $key "* ]] || fail "ConfigMap key $key is read by no binary"
done < <(awk '/^data:/ {d=1; next} d && /^  [A-Z]/ {sub(/:.*/, ""); sub(/^  /, ""); print}' <<<"$full_configmap")
# Every variable the binary names as mandatory is rendered.
for var in $(grep -ho 'errors.New("[A-Z_]* is required' "$repo_dir"/cmd/api/config.go | sed -E 's/errors.New\("//; s/ is required//' | sort -u) \
  LINEHAUL_CONSUMER_GROUP NODE_TOPOLOGY_CONSUMER_GROUP SHIPPING_CONSUMER_GROUP CUSTOMER_ORDERING_CONSUMER_GROUP; do
  grep -q "name: $var\$" <<<"$api_deployment" || fail "the api Deployment does not render $var, which cmd/api requires"
done

# Tuned config.* values reach the Deployment and the ConfigMap the api mounts.
for kv in OUTBOX_RELAY_INTERVAL=2s OUTBOX_MAX_ATTEMPTS=5 SHUTDOWN_DRAIN_DELAY=7s LOG_LEVEL=debug HTTP_ADDR=:9090; do
  [[ "$(env_value "$rendered_all" "${kv%%=*}")" == "${kv#*=}" ]] || fail "config value for ${kv%%=*} is not rendered into the Deployment"
  grep -q "^  ${kv%%=*}: \"${kv#*=}\"" <<<"$full_configmap" || fail "config value for ${kv%%=*} is not rendered into the ConfigMap"
done
grep -q 'OUTBOX_MAX_ATTEMPTS: "20"' <<<"$configmap" || fail "OUTBOX_MAX_ATTEMPTS must default to 20"
grep -q 'OUTBOX_RELAY_INTERVAL' <<<"$configmap" && fail "OUTBOX_RELAY_INTERVAL must stay unrendered while empty (the binary default applies)"
unlimited="$(helm template "$release" "$chart_dir" "${base[@]}" --set config.outboxMaxAttempts=0 --show-only templates/configmap.yaml)"
grep -q 'OUTBOX_MAX_ATTEMPTS: "0"' <<<"$unlimited" || fail "config.outboxMaxAttempts=0 is not rendered"

# Mandatory configuration is rendered from values.
[[ "$(env_value "$api_deployment" KAFKA_BROKERS)" == "kafka.example.invalid:9092" ]] || fail "KAFKA_BROKERS is not rendered from kafka.brokers"
grep -q '^  KAFKA_BROKERS: "kafka.example.invalid:9092"' <<<"$configmap" || fail "the ConfigMap does not carry KAFKA_BROKERS"
for g in "${groups[@]}"; do
  var="$(sed -E 's/([a-z])([A-Z])/\1_\2/g' <<<"${g%%:*}" | tr '[:lower:]' '[:upper:]')"
  [[ "$(env_value "$api_deployment" "$var")" == "${g#*:}" ]] || fail "the api Deployment does not render $var=${g#*:}"
  grep -q "^  $var: \"${g#*:}\"" <<<"$configmap" || fail "the ConfigMap does not carry $var=${g#*:}"
  [[ "${g#*:}" == last-mile-delivery-* ]] || fail "test fixture: group ${g#*:} is not service-prefixed"
done
# A group id is never derived from the pod name.
if grep -qE 'fieldRef|metadata\.name|POD_NAME|HOSTNAME' <<<"$api_deployment"; then
  fail "a consumer group (or anything else) must not be derived from the pod name"
fi

# DATABASE_URL: Secret only (secretKeyRef), never the ConfigMap.
grep -A4 'name: DATABASE_URL$' <<<"$api_deployment" | grep -q 'secretKeyRef:' || fail "DATABASE_URL must come from a Secret (secretKeyRef)"
if grep -qE '^  (MIGRATIONS_)?DATABASE_URL:' <<<"$full_configmap"; then fail "a DSN must never land in the ConfigMap"; fi
if grep -q 'example.invalid:5432' <<<"$full_configmap"; then fail "the DSN leaked into the ConfigMap"; fi
grep -A5 'name: MIGRATIONS_DATABASE_URL$' <<<"$api_deployment" | grep -q 'optional: true' \
  || fail "MIGRATIONS_DATABASE_URL must be an optional secretKeyRef (the binary falls back to DATABASE_URL)"
existing="$(helm template "$release" "$chart_dir" --set database.existingSecret=my-db --set kafka.brokers=k:9092 \
  --set config.linehaulConsumerGroup=a --set config.nodeTopologyConsumerGroup=b --set config.shippingConsumerGroup=c --set config.customerOrderingConsumerGroup=d)"
grep -A4 'name: DATABASE_URL$' <<<"$existing" | grep -q 'name: my-db' || fail "database.existingSecret is not used for DATABASE_URL"
if grep -q 'kind: Secret' <<<"$existing"; then fail "a Secret must not be created when database.existingSecret is set"; fi

# No *_MODE or permissive/in-memory wording anywhere in the render or NOTES.
render_all="$(helm template "$release" "$chart_dir" "${base[@]}" "${everything[@]}")"
if grep -qE '^\s+- name: [A-Z_]*_MODE$' <<<"$render_all"; then fail "the render carries a *_MODE variable"; fi
if grep -qiE 'in-memory|silently runs|permissive' <<<"$render_all"$'\n'"$(cat "$chart_dir/templates/NOTES.txt")"; then
  fail "the render or NOTES.txt mentions an in-memory / permissive mode"
fi

# Pod hardening.
for needle in 'runAsNonRoot: true' 'readOnlyRootFilesystem: true' 'allowPrivilegeEscalation: false' '- ALL' 'type: RuntimeDefault' \
  'path: /healthz' 'path: /readyz'; do
  grep -q -- "$needle" <<<"$api_deployment" || fail "the api Deployment lacks: $needle"
done
grep -A3 'capabilities:' <<<"$api_deployment" | grep -q 'drop:' || fail "capabilities.drop is missing"
[[ "$(grep -c 'readOnlyRootFilesystem: true' <<<"$api_deployment")" == 1 ]] || fail "readOnlyRootFilesystem must be set on the container"
if grep -qE 'privileged: true|readOnlyRootFilesystem: false|allowPrivilegeEscalation: true' <<<"$api_deployment"; then fail "weakened hardening in the render"; fi

# Shutdown room: the floor is computed from the binary's own bounds
# (cmd/api/main.go): drain delay + HTTP shutdownTimeout + workerDrainTimeout for
# every consumer (awaited one after the other) + workerDrainTimeout for the relay.
const_seconds() { grep -E "^[[:space:]]+$1[[:space:]]*=" "$repo_dir/cmd/api/main.go" | sed -E 's/.*= *([0-9]+) *\* *time.Second.*/\1/'; }
http_s="$(const_seconds shutdownTimeout)"; worker_s="$(const_seconds workerDrainTimeout)"; drain_s="$(const_seconds defaultShutdownDrainDelay)"
[[ -n "$http_s" && -n "$worker_s" && -n "$drain_s" ]] || fail "could not read the shutdown bounds from cmd/api/main.go"
consumers="${#groups[@]}"
floor=$(( drain_s + http_s + worker_s * (consumers + 1) ))
[[ "$(env_value "$api_deployment" SHUTDOWN_DRAIN_DELAY)" == "${drain_s}s" ]] || fail "the chart default drain delay differs from the binary's (${drain_s}s)"
grace="$(grep -m1 'terminationGracePeriodSeconds:' <<<"$api_deployment" | sed -E 's/.*: *//')"
(( grace >= floor )) || fail "terminationGracePeriodSeconds $grace is below the sum of the binary's shutdown bounds ($floor)"

# --- refusals: the mandatory values name themselves ---------------------------------
expect_refusal() { # expect_refusal <why> <needle> <helm args...>
  local why="$1" needle="$2" err; shift 2
  if err="$(helm template "$release" "$chart_dir" "$@" 2>&1)"; then
    fail "the chart must refuse to render: $why"
  fi
  grep -qF -- "$needle" <<<"$err" || fail "the refusal for '$why' does not name '$needle':
$err"
}
mandatory_except() { # mandatory_except <database|kafka|<group key>>
  local skip="$1" out=()
  [[ "$skip" == database ]] || out+=(--set database.url=postgres://u@h/db)
  [[ "$skip" == kafka ]] || out+=(--set kafka.brokers=k:9092)
  for g in "${groups[@]}"; do
    [[ "${g%%:*}" == "$skip" ]] || out+=(--set "config.${g%%:*}=${g#*:}")
  done
  printf '%s\n' "${out[@]}"
}
refusal_without() { # refusal_without <value to leave out> <needle>
  local args=()
  while IFS= read -r line; do args+=("$line"); done < <(mandatory_except "$1")
  expect_refusal "no $1" "$2" "${args[@]}"
}
refusal_without database "database.url or database.existingSecret"
refusal_without kafka "kafka.brokers"
for g in "${groups[@]}"; do
  refusal_without "${g%%:*}" "config.${g%%:*}"
  expect_refusal "blank ${g%%:*}" "config.${g%%:*}" "${base[@]}" --set "config.${g%%:*}= "
done
expect_refusal "a *_MODE through extraEnv" "_MODE" "${base[@]}" --set 'extraEnv[0].name=LINEHAUL_MODE' --set 'extraEnv[0].value=permissive'
expect_refusal "a lowercase-valued *_MODE through extraEnv" "_MODE" "${base[@]}" --set 'extraEnv[0].name=DEMAND_MODE' --set 'extraEnv[0].value=kafka'
helm template "$release" "$chart_dir" "${base[@]}" --set 'extraEnv[0].name=GOMAXPROCS' --set 'extraEnv[0].value=2' | grep -q 'name: GOMAXPROCS' \
  || fail "a legitimate extraEnv entry must render"
expect_refusal "a grace period below the floor" "terminationGracePeriodSeconds" "${base[@]}" --set "terminationGracePeriodSeconds=$((floor - 1))"
expect_refusal "no grace period" "terminationGracePeriodSeconds" "${base[@]}" --set terminationGracePeriodSeconds=0
helm template "$release" "$chart_dir" "${base[@]}" --set "terminationGracePeriodSeconds=$floor" >/dev/null \
  || fail "a $floor s grace period must still render"
# The floor follows the drain delay.
expect_refusal "a long drain delay with the default grace period" "terminationGracePeriodSeconds" "${base[@]}" --set config.shutdownDrainDelay=30s
helm template "$release" "$chart_dir" "${base[@]}" --set config.shutdownDrainDelay=30s --set terminationGracePeriodSeconds=$((30 + floor - drain_s)) >/dev/null \
  || fail "a 30s drain delay with a grace period of its own floor must render"
expect_refusal "a drain delay that is not whole seconds" "config.shutdownDrainDelay" "${base[@]}" --set config.shutdownDrainDelay=1m

# --- observability (docs/adr/0008, fleet standard item 7) ---------------------
# The api renders the fleet pipeline's env: the Collector endpoint, the service
# name, the version (image tag, appVersion when empty) and the environment.
otel_endpoint="otel-collector.observability.svc.cluster.local:4317"
[[ "$(env_value "$api_deployment" OTEL_EXPORTER_OTLP_ENDPOINT)" == "$otel_endpoint" ]] \
  || fail "the api Deployment does not render OTEL_EXPORTER_OTLP_ENDPOINT from otel.endpoint"
[[ "$(env_value "$api_deployment" OTEL_SERVICE_NAME)" == "last-mile-delivery" ]] \
  || fail "the api Deployment does not render OTEL_SERVICE_NAME=last-mile-delivery from otel.serviceName"
[[ "$(env_value "$api_deployment" SERVICE_VERSION)" == "0.1.0" ]] \
  || fail "SERVICE_VERSION must default to the chart appVersion"
[[ "$(env_value "$api_deployment" ENVIRONMENT)" == "production" ]] || fail "ENVIRONMENT must come from environment"
tagged="$(helm template "$release" "$chart_dir" "${base[@]}" --set image.tag=v9.9.9 --set otel.serviceName=lmd --set otel.endpoint=http://collector:4317 \
  --set environment=staging --show-only templates/deployment.yaml)"
[[ "$(env_value "$tagged" SERVICE_VERSION)" == "v9.9.9" ]] || fail "SERVICE_VERSION must follow image.tag"
[[ "$(env_value "$tagged" OTEL_SERVICE_NAME)" == "lmd" ]] || fail "OTEL_SERVICE_NAME must follow otel.serviceName"
[[ "$(env_value "$tagged" OTEL_EXPORTER_OTLP_ENDPOINT)" == "http://collector:4317" ]] || fail "OTEL_EXPORTER_OTLP_ENDPOINT must follow otel.endpoint"
[[ "$(env_value "$tagged" ENVIRONMENT)" == "staging" ]] || fail "ENVIRONMENT must follow environment"
# otel.enabled=false renders no OTEL_* env (SERVICE_VERSION stays: it also labels the logs' build).
otel_off="$(helm template "$release" "$chart_dir" "${base[@]}" --set otel.enabled=false --set mcp.enabled=true --set a2a.enabled=true \
  --set analytics.enabled=true --set analytics.database.projectorUrl=postgres://projector@example.invalid:5432/analytics)"
if grep -q 'name: OTEL_' <<<"$otel_off"; then fail "otel.enabled=false must render no OTEL_* env in any component"; fi
grep -q 'name: SERVICE_VERSION$' <<<"$otel_off" || fail "SERVICE_VERSION must still render with otel.enabled=false"
# The values are chart-owned: extraEnv may not set them a second time.
for owned in OTEL_SERVICE_NAME OTEL_EXPORTER_OTLP_ENDPOINT SERVICE_VERSION ENVIRONMENT; do
  err="$(helm template "$release" "$chart_dir" "${base[@]}" --set "extraEnv[0].name=$owned" --set 'extraEnv[0].value=x' 2>&1)" \
    && fail "extraEnv must not be able to set $owned"
  grep -qF "extraEnv sets $owned" <<<"$err" || fail "the refusal for extraEnv $owned does not name it: $err"
done

# Optional resources are off by default and render when asked.
default_render="$(helm template "$release" "$chart_dir" "${base[@]}")"
for kind in HorizontalPodAutoscaler Ingress HTTPRoute; do
  if grep -q "kind: $kind" <<<"$default_render"; then fail "$kind must not render by default"; fi
  grep -q "kind: $kind" <<<"$render_all" || fail "$kind did not render when enabled"
done
if grep -q 'replicas:' <<<"$rendered_all"; then fail "the Deployment must omit replicas while the HPA owns them"; fi

# --- optional components (ADR 0006 mcp, ADR 0009 a2a, the web remote) ----------
render_opt() { helm template "$release" "$chart_dir" "${base[@]}" "$@"; }
# render_only_opt <template> <extra helm args...>
render_only_opt() { local t="$1"; shift; render_opt "$@" --show-only "templates/$t"; }

# Every optional component is OFF by default: a default render is the api alone.
for c in mcp a2a frontend analytics-projector analytics-reports; do
  if grep -q "app.kubernetes.io/component: $c\$" <<<"$default_render"; then
    fail "the $c component must not render while its enabled flag is false"
  fi
done

# binary_env_of <main.go...>: the env literals one binary reads.
binary_env_of() {
  local f
  for f in "$@"; do
    grep -hoE '[Gg]etenv\("[A-Z][A-Z0-9_]*"' "$f" || true
    grep -hoE 'os\.Getenv\("[A-Z][A-Z0-9_]*"' "$f" || true
    # the analytics binaries read through an injected env("X") (ADR 0012)
    grep -hoE '[^A-Za-z]env\("[A-Z][A-Z0-9_]*"' "$f" || true
  done | sed -E 's/.*"([A-Z0-9_]+)".*/\1/' | sort -u
}
# assert_env_rendered <rendered> <label> <vars...>
assert_env_rendered() {
  local rendered="$1" label="$2"; shift 2
  local var
  for var in "$@"; do
    grep -q "name: $var\$" <<<"$rendered" || fail "$label does not render $var, which its binary reads"
  done
}

# mcp: its own env, never the api ConfigMap, never Kafka (ADR 0006).
mcp_dep="$(render_only_opt mcp-deployment.yaml --set mcp.enabled=true)"
grep -q 'app.kubernetes.io/component: mcp' <<<"$mcp_dep" || fail "the mcp Deployment was not rendered with mcp.enabled=true"
grep -q 'command: \["/app/mcp"\]' <<<"$mcp_dep" || fail "the mcp Deployment must run /app/mcp"
if grep -q 'configMapRef:' <<<"$mcp_dep"; then fail "mcp-deployment.yaml must not mount the api ConfigMap"; fi
if grep -Eq 'name: (KAFKA_BROKERS|OUTBOX_[A-Z_]+|[A-Z]+_CONSUMER_GROUP)$' <<<"$mcp_dep"; then
  fail "the mcp Deployment must not get Kafka/relay/consumer env (read-only, never dials Kafka)"
fi
# shellcheck disable=SC2207
mcp_vars=($(binary_env_of "$repo_dir/cmd/mcp/main.go" "$repo_dir/cmd/mcp/telemetry.go"))
(( ${#mcp_vars[@]} >= 4 )) || fail "found only ${#mcp_vars[@]} env literals in cmd/mcp/main.go; the scan is looking in the wrong place"
assert_env_rendered "$mcp_dep" "the mcp Deployment" "${mcp_vars[@]}" DATABASE_URL MIGRATIONS_DATABASE_URL \
  OTEL_SERVICE_NAME OTEL_EXPORTER_OTLP_ENDPOINT
[[ "$(env_value "$mcp_dep" OTEL_SERVICE_NAME)" == "last-mile-delivery-mcp" ]] || fail "the mcp component must export as <otel.serviceName>-mcp"
[[ "$(env_value "$mcp_dep" OTEL_EXPORTER_OTLP_ENDPOINT)" == "$otel_endpoint" ]] || fail "the mcp component must export to otel.endpoint"
mcp_named="$(render_only_opt mcp-deployment.yaml --set mcp.enabled=true --set otel.serviceName=lmd)"
[[ "$(env_value "$mcp_named" OTEL_SERVICE_NAME)" == "lmd-mcp" ]] || fail "the mcp service name must follow otel.serviceName"
grep -A4 'name: DATABASE_URL$' <<<"$mcp_dep" | grep -q 'secretKeyRef:' || fail "the mcp DATABASE_URL must come from a Secret (secretKeyRef)"
grep -A5 'name: MIGRATIONS_DATABASE_URL$' <<<"$mcp_dep" | grep -q 'optional: true' \
  || fail "the mcp MIGRATIONS_DATABASE_URL must be an optional secretKeyRef"
grep -q 'path: /healthz' <<<"$mcp_dep" || fail "the mcp Deployment must probe /healthz (served by cmd/mcp)"
mcp_svc="$(render_only_opt mcp-service.yaml --set mcp.enabled=true)"
grep -q 'kind: Service' <<<"$mcp_svc" || fail "the mcp Service was not rendered with mcp.enabled=true"
# The Kong route is a separate opt-in, and rewrites /api/mcp/last-mile-delivery to /mcp.
if grep -q 'kind: HTTPRoute' <<<"$mcp_dep$mcp_svc"; then fail "the mcp route must not render while mcp.route.enabled is false"; fi
mcp_route="$(render_only_opt mcp-route.yaml --set mcp.enabled=true --set mcp.route.enabled=true \
  --set mcp.route.parentRefs[0].name=warehouse-gateway --set mcp.route.parentRefs[0].namespace=kong)"
grep -q 'value: /api/mcp/last-mile-delivery' <<<"$mcp_route" || fail "the mcp HTTPRoute must match the fleet host path"
grep -q 'replacePrefixMatch: /mcp' <<<"$mcp_route" || fail "the mcp HTTPRoute must rewrite the prefix to /mcp"

# a2a (docs/adr/0009): the read-only A2A agent. Its own env, never the api
# ConfigMap, never Kafka or the outbox (no write skill exists), on port 8093.
a2a_dep="$(render_only_opt a2a-deployment.yaml --set a2a.enabled=true)"
grep -q 'app.kubernetes.io/component: a2a' <<<"$a2a_dep" || fail "the a2a Deployment was not rendered with a2a.enabled=true"
grep -q 'command: \["/app/a2a"\]' <<<"$a2a_dep" || fail "the a2a Deployment must run /app/a2a"
if grep -q 'configMapRef:' <<<"$a2a_dep"; then fail "a2a-deployment.yaml must not mount the api ConfigMap"; fi
if grep -Eq 'name: (KAFKA_BROKERS|EVENT_PUBLISHER|OUTBOX_[A-Z_]+|[A-Z]+_CONSUMER_GROUP)$' <<<"$a2a_dep"; then
  fail "the a2a Deployment must not get Kafka/relay/consumer/publisher env (read-only agent, never dials Kafka)"
fi
# shellcheck disable=SC2207
a2a_vars=($(binary_env_of "$repo_dir/cmd/a2a/main.go" "$repo_dir/cmd/a2a/telemetry.go"))
(( ${#a2a_vars[@]} >= 4 )) || fail "found only ${#a2a_vars[@]} env literals in cmd/a2a/main.go; the scan is looking in the wrong place"
assert_env_rendered "$a2a_dep" "the a2a Deployment" "${a2a_vars[@]}" DATABASE_URL MIGRATIONS_DATABASE_URL \
  OTEL_SERVICE_NAME OTEL_EXPORTER_OTLP_ENDPOINT
# Every variable cmd/a2a reports as "<VAR> is required" is rendered. The regex
# allows digits: A2A_AGENT_URL would otherwise be read as A_AGENT_URL and the
# check would fail for the wrong reason.
# shellcheck disable=SC2207
a2a_required=($(grep -hoE 'errors\.New\("[A-Z][A-Z0-9_]+ is required' "$repo_dir"/cmd/a2a/*.go | sed -E 's/errors\.New\("//; s/ is required//' | sort -u))
(( ${#a2a_required[@]} >= 2 )) || fail "found only ${#a2a_required[@]} mandatory variables in cmd/a2a; the scan is looking in the wrong place"
for var in "${a2a_required[@]}"; do
  grep -q "name: $var\$" <<<"$a2a_dep" || fail "the a2a Deployment does not render $var, which cmd/a2a requires"
done
[[ "$(env_value "$a2a_dep" A2A_ADDR)" == ":8093" ]] || fail "the a2a agent must listen on :8093 (8080 is the api, 8090 the mcp server)"
[[ "$(env_value "$a2a_dep" OTEL_SERVICE_NAME)" == "last-mile-delivery-a2a" ]] || fail "the a2a component must export as <otel.serviceName>-a2a"
a2a_named="$(render_only_opt a2a-deployment.yaml --set a2a.enabled=true --set otel.serviceName=lmd)"
[[ "$(env_value "$a2a_named" OTEL_SERVICE_NAME)" == "lmd-a2a" ]] || fail "the a2a service name must follow otel.serviceName"
grep -A4 'name: DATABASE_URL$' <<<"$a2a_dep" | grep -q 'secretKeyRef:' || fail "the a2a DATABASE_URL must come from a Secret (secretKeyRef)"
grep -A5 'name: MIGRATIONS_DATABASE_URL$' <<<"$a2a_dep" | grep -q 'optional: true' \
  || fail "the a2a MIGRATIONS_DATABASE_URL must be an optional secretKeyRef"
grep -q 'path: /healthz' <<<"$a2a_dep" || fail "the a2a Deployment must probe /healthz (served by cmd/a2a)"
# The Agent Card must advertise a dialable absolute URL: it defaults to the
# release's in-cluster Service DNS (namespace-derived, so pattern-match) and
# stays overridable.
a2a_url="$(env_value "$a2a_dep" A2A_AGENT_URL || true)" # a missing var must reach the fail message below, not abort under set -e
[[ "$a2a_url" =~ ^http://[a-z0-9.-]+-a2a\.[a-z0-9-]+\.svc\.cluster\.local:8093/$ ]] \
  || fail "A2A_AGENT_URL default is not the in-cluster Service DNS: '$a2a_url'"
a2a_override="$(render_only_opt a2a-deployment.yaml --set a2a.enabled=true --set a2a.agentUrl=http://gw.example/api/a2a/last-mile-delivery/)"
[[ "$(env_value "$a2a_override" A2A_AGENT_URL || true)" == "http://gw.example/api/a2a/last-mile-delivery/" ]] \
  || fail "a2a.agentUrl does not override A2A_AGENT_URL"
a2a_svc="$(render_only_opt a2a-service.yaml --set a2a.enabled=true)"
grep -q 'kind: Service' <<<"$a2a_svc" || fail "the a2a Service was not rendered with a2a.enabled=true"
grep -q 'port: 8093' <<<"$a2a_svc" || fail "the a2a Service must serve port 8093"
# The Kong route is a separate opt-in, and rewrites /api/a2a/last-mile-delivery to /.
if grep -q 'kind: HTTPRoute' <<<"$a2a_dep$a2a_svc"; then fail "the a2a route must not render while a2a.route.enabled is false"; fi
a2a_route="$(render_only_opt a2a-route.yaml --set a2a.enabled=true --set a2a.route.enabled=true \
  --set a2a.route.parentRefs[0].name=warehouse-gateway --set a2a.route.parentRefs[0].namespace=kong)"
grep -q 'value: /api/a2a/last-mile-delivery' <<<"$a2a_route" || fail "the a2a HTTPRoute must match the fleet host path"
grep -q 'replacePrefixMatch: /$' <<<"$a2a_route" || fail "the a2a HTTPRoute must rewrite the prefix to /"

# The web remote: its own nginx Deployment + ClusterIP Service, no DB/Kafka
# env, and no route in this chart (the Nginx web gateway owns /mfes/last-mile-delivery/).
frontend_dep="$(render_only_opt frontend-deployment.yaml --set frontend.enabled=true)"
frontend_svc="$(render_only_opt frontend-service.yaml --set frontend.enabled=true)"
grep -q 'app.kubernetes.io/component: frontend' <<<"$frontend_dep" || fail "the frontend Deployment was not rendered with frontend.enabled=true"
grep -q 'type: ClusterIP' <<<"$frontend_svc" || fail "the frontend Service must stay ClusterIP"
if grep -Eq 'name: (DATABASE_URL|KAFKA_BROKERS)$' <<<"$frontend_dep"; then fail "the frontend Deployment must not get database/Kafka env"; fi
if grep -qE 'kind: (Ingress|HTTPRoute)' <<<"$frontend_dep$frontend_svc"; then fail "frontend routing must not live in this chart"; fi

# --- analytics read side (ADR 0012): lm-projector + lm-reports -----------------
an=(--set analytics.enabled=true --set analytics.database.projectorUrl=postgres://projector@example.invalid:5432/analytics)
projector_dep="$(render_only_opt analytics-projector-deployment.yaml "${an[@]}")"
reports_dep="$(render_only_opt analytics-reports-deployment.yaml "${an[@]}")"
grep -q 'app.kubernetes.io/component: analytics-projector' <<<"$projector_dep" || fail "the projector Deployment was not rendered with analytics.enabled=true"
grep -q 'command: \["/app/lm-projector"\]' <<<"$projector_dep" || fail "the projector Deployment must run /app/lm-projector"
grep -q 'app.kubernetes.io/component: analytics-reports' <<<"$reports_dep" || fail "the reports Deployment was not rendered with analytics.enabled=true"
grep -q 'command: \["/app/lm-reports"\]' <<<"$reports_dep" || fail "the reports Deployment must run /app/lm-reports"
for dep in "$projector_dep" "$reports_dep"; do
  if grep -q 'configMapRef:' <<<"$dep"; then fail "the analytics Deployments must not mount the api ConfigMap"; fi
  if grep -Eq 'name: (DATABASE_URL|MIGRATIONS_DATABASE_URL|OUTBOX_[A-Z_]+|SHUTDOWN_DRAIN_DELAY|(LINEHAUL|NODE_TOPOLOGY|SHIPPING|CUSTOMER_ORDERING)_CONSUMER_GROUP)$' <<<"$dep"; then
    fail "the analytics Deployments must never get the OLTP DSN, relay or OLTP consumer env"
  fi
done
# Every env literal cmd/lm-projector reads is rendered, and every variable it requires.
# shellcheck disable=SC2207
projector_vars=($(binary_env_of "$repo_dir/cmd/lm-projector/main.go" "$repo_dir/cmd/lm-projector/telemetry.go"))
(( ${#projector_vars[@]} >= 8 )) || fail "found only ${#projector_vars[@]} env literals in cmd/lm-projector; the scan is looking in the wrong place"
assert_env_rendered "$projector_dep" "the projector Deployment" "${projector_vars[@]}" OTEL_SERVICE_NAME OTEL_EXPORTER_OTLP_ENDPOINT SERVICE_VERSION ENVIRONMENT
# shellcheck disable=SC2207
projector_required=($(grep -ohE '"[A-Z][A-Z0-9_]+ is required' "$repo_dir"/cmd/lm-projector/main.go | sed -E 's/^"//; s/ is required//' | sort -u || true))
(( ${#projector_required[@]} >= 2 )) || fail "found only ${#projector_required[@]} required variables in cmd/lm-projector/main.go"
assert_env_rendered "$projector_dep" "the projector Deployment (required)" "${projector_required[@]}"
# cmd/lm-reports: every literal but ANALYTICS_DATABASE_URL, its single-role local fallback,
# which the chart deliberately does NOT render (the reports pod gets the reader DSN only).
# shellcheck disable=SC2207
reports_vars=($(binary_env_of "$repo_dir/cmd/lm-reports/main.go" "$repo_dir/cmd/lm-reports/telemetry.go" | grep -vx 'ANALYTICS_DATABASE_URL'))
(( ${#reports_vars[@]} >= 6 )) || fail "found only ${#reports_vars[@]} env literals in cmd/lm-reports; the scan is looking in the wrong place"
binary_env_of "$repo_dir/cmd/lm-reports/main.go" | grep -qx 'ANALYTICS_DATABASE_URL' || fail "cmd/lm-reports no longer reads the ANALYTICS_DATABASE_URL fallback; drop this exception"
assert_env_rendered "$reports_dep" "the reports Deployment" "${reports_vars[@]}" OTEL_SERVICE_NAME OTEL_EXPORTER_OTLP_ENDPOINT SERVICE_VERSION ENVIRONMENT
if grep -Eq 'name: (KAFKA_BROKERS|ANALYTICS_DATABASE_URL|ANALYTICS_CONSUMER_GROUP)$' <<<"$reports_dep"; then
  fail "the reports Deployment gets neither Kafka nor any DSN but the reader's"
fi
[[ "$(env_value "$projector_dep" ADMIN_ADDR)" == ":8091" ]] || fail "ADMIN_ADDR must default to :8091"
[[ "$(env_value "$projector_dep" ANALYTICS_CONSUMER_GROUP)" == "last-mile-delivery-analytics" ]] || fail "the projector group must default to last-mile-delivery-analytics"
[[ "$(env_value "$projector_dep" KAFKA_BROKERS)" == "kafka.example.invalid:9092" ]] || fail "the projector KAFKA_BROKERS must come from kafka.brokers"
[[ "$(env_value "$reports_dep" HTTP_ADDR)" == ":8092" ]] || fail "the reports HTTP_ADDR must default to :8092"
[[ "$(env_value "$projector_dep" OTEL_SERVICE_NAME)" == "last-mile-delivery-projector" ]] || fail "the projector must export as <otel.serviceName>-projector"
[[ "$(env_value "$reports_dep" OTEL_SERVICE_NAME)" == "last-mile-delivery-reports" ]] || fail "the reports must export as <otel.serviceName>-reports"
[[ "$(env_value "$reports_dep" SERVICE_VERSION)" == "0.1.0" ]] || fail "the analytics SERVICE_VERSION must default to the chart appVersion"
grep -A4 'name: ANALYTICS_DATABASE_URL$' <<<"$projector_dep" | grep -q 'secretKeyRef:' || fail "ANALYTICS_DATABASE_URL must come from a Secret"
grep -A4 'name: ANALYTICS_READER_DATABASE_URL$' <<<"$reports_dep" | grep -q 'secretKeyRef:' || fail "ANALYTICS_READER_DATABASE_URL must come from a Secret"
# The reports Service (component analytics-reports, :80 -> http); the projector has none.
[[ "$(grep -c '^kind: Service' <<<"$reports_dep")" == 1 ]] || fail "the reports Service was not rendered"
grep -q 'port: 80$' <<<"$reports_dep" || fail "the reports Service must listen on :80"
analytics_all="$(render_opt "${an[@]}")"
if grep -B2 -A8 '^kind: Service' <<<"$analytics_all" | grep -q 'component: analytics-projector'; then fail "the projector must have no Service"; fi
# The analytics Secret: both keys, the reader falling back to the projector DSN; an
# existing Secret replaces it.
analytics_secret="$(render_only_opt analytics-secret.yaml "${an[@]}")"
[[ "$(grep -c 'postgres://projector@example.invalid:5432/analytics' <<<"$analytics_secret")" == 2 ]] \
  || fail "the analytics Secret must carry ANALYTICS_DATABASE_URL and the ANALYTICS_READER_DATABASE_URL fallback"
reader_secret="$(render_only_opt analytics-secret.yaml "${an[@]}" --set analytics.database.reportsUrl=postgres://reports@example.invalid/a)"
grep -q 'ANALYTICS_READER_DATABASE_URL: "postgres://reports@example.invalid/a"' <<<"$reader_secret" || fail "analytics.database.reportsUrl must be the reader DSN"
existing_an="$(render_opt --set analytics.enabled=true --set analytics.database.existingSecret=an-sec)"
grep -q 'name: an-sec' <<<"$existing_an" || fail "analytics.database.existingSecret is not referenced"
if grep -q 'name: last-mile-delivery-analytics$' <<<"$existing_an"; then fail "no analytics Secret may be created with analytics.database.existingSecret"; fi
# The Kong route is opt-in and rewrites to /reports.
if grep -q 'name: last-mile-delivery-reports$' <<<"$(grep -A3 'kind: HTTPRoute' <<<"$analytics_all")"; then
  fail "the reports HTTPRoute must not render while analytics.reports.route.enabled is false"
fi
reports_route="$(render_only_opt analytics-reports-route.yaml "${an[@]}" --set analytics.reports.route.enabled=true \
  --set analytics.reports.route.parentRefs[0].name=warehouse-gateway --set analytics.reports.route.parentRefs[0].namespace=kong)"
grep -q 'replacePrefixMatch: /reports' <<<"$reports_route" || fail "the reports HTTPRoute must rewrite its prefix to /reports"
grep -q 'value: /api/last-mile-delivery/reports' <<<"$reports_route" || fail "the reports HTTPRoute must listen on /api/last-mile-delivery/reports"
grep -q 'konghq.com/regex-priority: "10"$' <<<"$reports_route" || fail "the reports HTTPRoute must carry konghq.com/regex-priority \"10\" so it outranks the API prefix under Kong's traditional router"
grep -q 'name: last-mile-delivery-reports$' <<<"$reports_route" || fail "the reports HTTPRoute must target the reports Service"
an_off="$(render_opt --set analytics.reports.route.enabled=true --set analytics.database.projectorUrl=postgres://p@h/a)"
if grep -q 'component: analytics' <<<"$an_off"; then fail "nothing of analytics may render while analytics.enabled is false"; fi
# Refusals: a DSN source, the brokers and a consumer group.
expect_refusal "analytics without a DSN" "analytics.database.projectorUrl" "${base[@]}" --set analytics.enabled=true
expect_refusal "analytics without a consumer group" "analytics.projector.consumerGroup" "${base[@]}" "${an[@]}" --set analytics.projector.consumerGroup=
expect_refusal "analytics without brokers" "kafka.brokers" --set database.url=postgres://u@h/db \
  --set config.linehaulConsumerGroup=a --set config.nodeTopologyConsumerGroup=b --set config.shippingConsumerGroup=c --set config.customerOrderingConsumerGroup=d "${an[@]}"

# ALL optional components render TOGETHER (ct lint's values file).
together="$(helm template "$release" "$chart_dir" -f "$chart_dir/ci/all-components-values.yaml")"
for component in api mcp a2a frontend analytics-projector analytics-reports; do
  grep -q "app.kubernetes.io/component: $component\$" <<<"$together" || fail "the full render lacks the $component component"
done
[[ "$(grep -c '^kind: Deployment' <<<"$together")" == 6 ]] || fail "the full render must carry exactly the api, mcp, a2a, frontend, projector and reports Deployments"
if grep -E 'kind: (Ingress|HTTPRoute)' <<<"$together" | grep -q frontend; then
  fail "frontend routing must not live in this chart"
fi

echo "PASS: last-mile-delivery chart render assertions"
