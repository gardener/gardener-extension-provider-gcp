{{- define "name" -}}
gardener-extension-provider-gcp
{{- end -}}

{{- define "labels.app.key" -}}
app.kubernetes.io/name
{{- end -}}
{{- define "labels.app.value" -}}
{{ include "name" . }}
{{- end -}}

{{- define "labels" -}}
{{ include "labels.app.key" . }}: {{ include "labels.app.value" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{-  define "image" -}}
  {{- if hasPrefix "sha256:" .Values.image.tag }}
  {{- printf "%s@%s" .Values.image.repository .Values.image.tag }}
  {{- else }}
  {{- printf "%s:%s" .Values.image.repository .Values.image.tag }}
  {{- end }}
{{- end }}

{{- define "deploymentversion" -}}
apps/v1
{{- end -}}

{{- define "topologyAwareRouting.enabled" -}}
{{- if and .Values.gardener.seed .Values.gardener.seed.spec.settings.topologyAwareRouting.enabled }}
true
{{- end -}}
{{- end -}}

{{- define "seed.provider" -}}
  {{- if .Values.gardener.seed }}
{{- .Values.gardener.seed.provider }}
  {{- else -}}
""
  {{- end }}
{{- end -}}

{{- define "runtimeCluster.enabled" -}}
{{- if and .Values.gardener.runtimeCluster .Values.gardener.runtimeCluster.enabled }}
true
{{- end }}
{{- end -}}

{{- /*
Renders the parameters of the etcd StorageClass. The extension-wide defaults from
config.etcd.storage.parameters can be overridden per seed via the SeedConfig in the seed's
.spec.provider.providerConfig (see pkg/apis/gcp/v1alpha1/types_seed.go). The SeedConfig is
validated by the admission webhook, so it is not validated again here.
*/ -}}
{{- define "etcd.storage.parameters" -}}
{{- $params := deepCopy (.Values.config.etcd.storage.parameters | default dict) }}
{{- if and .Values.gardener.seed .Values.gardener.seed.spec }}
  {{- $storage := dig "provider" "providerConfig" "etcd" "storage" dict .Values.gardener.seed.spec }}
  {{- with $storage.type }}
    {{- $_ := set $params "type" . }}
  {{- end }}
  {{- with $storage.provisionedIops }}
    {{- /* JSON numbers arrive as float64, format them as integer to avoid e.g. "1e+06" */ -}}
    {{- $_ := set $params "provisioned-iops-on-create" (printf "%d" (int64 .)) }}
  {{- end }}
  {{- with $storage.provisionedThroughput }}
    {{- /* A quantity given as plain number (bytes per second) arrives as float64, format it as integer to avoid e.g. "2.62144e+08" */ -}}
    {{- $_ := set $params "provisioned-throughput-on-create" (ternary (printf "%d" (int64 .)) (toString .) (kindIs "float64" .)) }}
  {{- end }}
{{- end }}
{{- toYaml $params }}
{{- end -}}
