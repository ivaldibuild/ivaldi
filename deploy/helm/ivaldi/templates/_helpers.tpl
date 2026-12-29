{{/*
Expand the name of the chart.
*/}}
{{- define "ivaldi.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "ivaldi.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
The gateway's objects are named after the release, with a "-gateway" suffix.
*/}}
{{- define "ivaldi.gatewayFullname" -}}
{{- printf "%s-gateway" (include "ivaldi.fullname" . | trunc 55 | trimSuffix "-") }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "ivaldi.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels.
*/}}
{{- define "ivaldi.labels" -}}
app.kubernetes.io/name: {{ include "ivaldi.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{ include "ivaldi.releaseLabels" . }}
{{- end }}

{{/*
The labels besides the selector's: a pod template adds them to its selector
labels.
*/}}
{{- define "ivaldi.releaseLabels" -}}
helm.sh/chart: {{ include "ivaldi.chart" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: ivaldi
{{- end }}

{{/*
Selector labels: the component tells the control plane's pods from the
gateway's and the migration Job's.
*/}}
{{- define "ivaldi.selectorLabels" -}}
app.kubernetes.io/name: {{ include "ivaldi.name" .context }}
app.kubernetes.io/instance: {{ .context.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{- define "ivaldi.serviceAccountName" -}}
{{- default (include "ivaldi.fullname" .) .Values.serviceAccount.name }}
{{- end }}

{{/*
The image every component runs. An image tag cannot hold SemVer build
metadata's "+"; CI tags the image with "_" in its place, as Helm does in
labels.
*/}}
{{- define "ivaldi.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default (.Chart.AppVersion | replace "+" "_") }}
{{- end }}

{{- define "ivaldi.externalURL" -}}
{{- $url := required "externalURL is required, such as https://ivaldi.example.com" .Values.externalURL | trimSuffix "/" }}
{{- $parsed := urlParse $url }}
{{- if or (not (has $parsed.scheme (list "http" "https"))) (not $parsed.host) (ne $parsed.path "") }}
{{- fail (printf "externalURL %q must be an absolute http or https URL with no path" .Values.externalURL) }}
{{- end }}
{{- $url }}
{{- end }}

{{/*
The host the Ingress and HTTPRoute serve: externalURL's, without a port.
*/}}
{{- define "ivaldi.host" -}}
{{- (urlParse (include "ivaldi.externalURL" .)).hostname }}
{{- end }}

{{- define "ivaldi.secretsDir" -}}
/etc/ivaldi/secrets
{{- end }}

{{/*
The files mounted into the control plane, as a YAML map from file name to
{secretName, key}. The configuration's *_file keys are set from the same map,
so a file is configured exactly when it is mounted.
*/}}
{{- define "ivaldi.controlPlaneFiles" -}}
{{- $s := .Values.secrets }}
{{- $files := dict }}
{{- range $i, $ref := $s.signingKeys }}
{{- $_ := set $files (printf "signing-key-%d.pem" $i) $ref }}
{{- end }}
{{- range $i, $ref := $s.federationSigningKeys }}
{{- $_ := set $files (printf "federation-signing-key-%d.pem" $i) $ref }}
{{- end }}
{{- $single := dict
  "admin-password" $s.adminPassword
  "github-app-private-key.pem" $s.githubApp.privateKey
  "github-app-client-secret" $s.githubApp.clientSecret
  "google-client-secret" $s.signIn.google
  "github-client-secret" $s.signIn.github
  "oidc-client-secret" $s.signIn.oidc
  "key-encryption-key" $s.keyEncryptionKey
  "smtp-password" $s.smtpPassword
  "email-api-key" $s.emailAPIKey
}}
{{- range $file, $ref := $single }}
{{- if $ref.secretName }}
{{- $_ := set $files $file $ref }}
{{- end }}
{{- end }}
{{- if .Values.gateway.enabled }}
{{- $key := .Values.gateway.key }}
{{- $_ := set $files "gateway-public-key.pem" (dict "secretName" (required "gateway.key.secretName is required with gateway.enabled" $key.secretName) "key" $key.publicKey) }}
{{- end }}
{{- $files = merge $files (include "ivaldi.redisFiles" . | fromYaml) }}
{{- toYaml $files }}
{{- end }}

{{/*
Which modules the gateway serves, as its own configuration says: "true" or
empty, with the gateway's defaults.
*/}}
{{- define "ivaldi.webhooksEnabled" -}}
{{- if and .Values.gateway.enabled (dig "gateway" "webhooks" "enabled" true (.Values.config | default dict)) }}true{{ end }}
{{- end }}

{{- define "ivaldi.mcpEnabled" -}}
{{- if and .Values.gateway.enabled (dig "gateway" "mcp" "enabled" false (.Values.config | default dict)) }}true{{ end }}
{{- end }}

{{- define "ivaldi.mcpPath" -}}
{{- dig "gateway" "mcp" "path" "/mcp" (.Values.config | default dict) }}
{{- end }}

{{/*
The files mounted into the gateway.
*/}}
{{- define "ivaldi.gatewayFiles" -}}
{{- $files := include "ivaldi.redisFiles" . | fromYaml }}
{{- $key := .Values.gateway.key }}
{{- $_ := set $files "gateway-private-key.pem" (dict "secretName" (required "gateway.key.secretName is required with gateway.enabled" $key.secretName) "key" $key.privateKey) }}
{{- if include "ivaldi.webhooksEnabled" . }}
{{- $webhook := .Values.gateway.githubWebhookSecret }}
{{- $_ := set $files "github-webhook-secret" (dict "secretName" (required "gateway.githubWebhookSecret.secretName is required unless config.gateway.webhooks.enabled is false" $webhook.secretName) "key" $webhook.key) }}
{{- end }}
{{- toYaml $files }}
{{- end }}

{{/*
Redis's files, which both components read.
*/}}
{{- define "ivaldi.redisFiles" -}}
{{- $files := dict }}
{{- if .Values.secrets.redisPassword.secretName }}
{{- $_ := set $files "redis-password" .Values.secrets.redisPassword }}
{{- end }}
{{- if .Values.secrets.redisCA.secretName }}
{{- $_ := set $files "redis-ca.crt" .Values.secrets.redisCA }}
{{- end }}
{{- toYaml $files }}
{{- end }}

{{/*
A projected volume holding the files in a map from file name to
{secretName, key}. Call with (dict "name" … "files" …).
*/}}
{{- define "ivaldi.secretsVolume" -}}
- name: {{ .name }}
  projected:
    defaultMode: 0440
    sources:
      {{- range $file, $ref := .files }}
      - secret:
          name: {{ $ref.secretName }}
          items:
            - key: {{ $ref.key }}
              path: {{ $file }}
      {{- end }}
{{- end }}

{{/*
The configuration file both components read: config, with what the chart
owns set over it.
*/}}
{{- define "ivaldi.config" -}}
{{- $dir := include "ivaldi.secretsDir" . }}
{{- $external := include "ivaldi.externalURL" . }}
{{- $files := include "ivaldi.controlPlaneFiles" . | fromYaml }}
{{- $cfg := deepCopy (.Values.config | default dict) }}

{{- if not (dig "redis" "address" "" $cfg) }}
{{- fail "config.redis.address is required: the Redis or Valkey server, host:port" }}
{{- end }}
{{- if and (not .Values.secrets.signingKeys) (not (dig "auth" "ephemeral_signing_key" false $cfg)) }}
{{- fail "secrets.signingKeys needs at least one PEM private key that signs access tokens" }}
{{- end }}

{{- $_ := set $cfg "external_url" $external }}
{{- $_ := set $cfg "host" "" }}
{{- $_ := set $cfg "port" 8660 }}

{{- $auth := get $cfg "auth" | default dict }}
{{- $_ := set $cfg "auth" $auth }}
{{- if not (hasKey $auth "login_url") }}
{{- $_ := set $auth "login_url" (printf "%s/login" $external) }}
{{- end }}
{{- $webClient := get $auth "web_client" | default dict }}
{{- $_ := set $auth "web_client" $webClient }}
{{- if not (hasKey $webClient "redirect_uris") }}
{{- $_ := set $webClient "redirect_uris" (list (printf "%s/auth/callback" $external)) }}
{{- end }}
{{- $signing := list }}
{{- range $i, $_ := .Values.secrets.signingKeys }}
{{- $signing = append $signing (printf "%s/signing-key-%d.pem" $dir $i) }}
{{- end }}
{{- if $signing }}
{{- $_ := set $auth "signing_key_files" $signing }}
{{- end }}
{{- $providers := get $auth "providers" | default dict }}
{{- range $provider := list "google" "github" "oidc" }}
{{- if hasKey $files (printf "%s-client-secret" $provider) }}
{{- $p := get $providers $provider | default dict }}
{{- $_ := set $p "client_secret_file" (printf "%s/%s-client-secret" $dir $provider) }}
{{- $_ := set $providers $provider $p }}
{{- $_ := set $auth "providers" $providers }}
{{- end }}
{{- end }}

{{- if hasKey $files "admin-password" }}
{{- $bootstrap := get $cfg "bootstrap" | default dict }}
{{- $_ := set $bootstrap "admin_password_file" (printf "%s/admin-password" $dir) }}
{{- $_ := set $cfg "bootstrap" $bootstrap }}
{{- end }}

{{- $redis := get $cfg "redis" }}
{{- if hasKey $files "redis-password" }}
{{- $_ := set $redis "password_file" (printf "%s/redis-password" $dir) }}
{{- end }}
{{- if hasKey $files "redis-ca.crt" }}
{{- $_ := set $redis "ca_file" (printf "%s/redis-ca.crt" $dir) }}
{{- end }}

{{- if or (hasKey $files "github-app-private-key.pem") (hasKey $files "github-app-client-secret") }}
{{- $vc := get $cfg "version_control" | default dict }}
{{- $github := get $vc "github" | default dict }}
{{- if hasKey $files "github-app-private-key.pem" }}
{{- $_ := set $github "private_key_file" (printf "%s/github-app-private-key.pem" $dir) }}
{{- end }}
{{- if hasKey $files "github-app-client-secret" }}
{{- $_ := set $github "client_secret_file" (printf "%s/github-app-client-secret" $dir) }}
{{- end }}
{{- $_ := set $vc "github" $github }}
{{- $_ := set $cfg "version_control" $vc }}
{{- end }}

{{- $federation := list }}
{{- range $i, $_ := .Values.secrets.federationSigningKeys }}
{{- $federation = append $federation (printf "%s/federation-signing-key-%d.pem" $dir $i) }}
{{- end }}
{{- if $federation }}
{{- $stores := get $cfg "secret_stores" | default dict }}
{{- $_ := set $stores "federation" (dict "signing_key_files" $federation) }}
{{- $_ := set $cfg "secret_stores" $stores }}
{{- end }}

{{- if hasKey $files "key-encryption-key" }}
{{- $_ := set $cfg "encryption" (dict "provider" "local" "local_key_file" (printf "%s/key-encryption-key" $dir)) }}
{{- end }}

{{- range $file, $key := dict "smtp-password" "password_file" "email-api-key" "api_key_file" }}
{{- if hasKey $files $file }}
{{- $notifications := get $cfg "notifications" | default dict }}
{{- $email := get $notifications "email" | default dict }}
{{- $_ := set $email $key (printf "%s/%s" $dir $file) }}
{{- $_ := set $notifications "email" $email }}
{{- $_ := set $cfg "notifications" $notifications }}
{{- end }}
{{- end }}

{{- if .Values.gateway.enabled }}
{{- $platform := get $cfg "platform" | default dict }}
{{- $workloads := list }}
{{- range (get $platform "workloads" | default list) }}
{{- if ne .name "gateway" }}
{{- $workloads = append $workloads . }}
{{- end }}
{{- end }}
{{- $workloads = append $workloads (dict "name" "gateway" "component" "gateway" "public_key_files" (list (printf "%s/gateway-public-key.pem" $dir))) }}
{{- $_ := set $platform "workloads" $workloads }}
{{- $_ := set $cfg "platform" $platform }}

{{- $gateway := get $cfg "gateway" | default dict }}
{{- $_ := set $gateway "host" "" }}
{{- $_ := set $gateway "port" 8663 }}
{{- $_ := set $gateway "control_plane_url" (printf "http://%s:%v" (include "ivaldi.fullname" .) .Values.controlPlane.service.port) }}
{{- $_ := set $gateway "identity" (dict "private_key_file" (printf "%s/gateway-private-key.pem" $dir)) }}
{{- if include "ivaldi.webhooksEnabled" . }}
{{- $webhooks := get $gateway "webhooks" | default dict }}
{{- $github := get $webhooks "github" | default dict }}
{{- $_ := set $github "secret_file" (printf "%s/github-webhook-secret" $dir) }}
{{- $_ := set $webhooks "github" $github }}
{{- $_ := set $gateway "webhooks" $webhooks }}
{{- end }}
{{- $_ := set $cfg "gateway" $gateway }}
{{- end }}

{{- toYaml $cfg }}
{{- end }}

{{/*
The pod and container security settings every component shares. The image
is distroless and runs as nonroot (65532).
*/}}
{{- define "ivaldi.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "ivaldi.securityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
{{- end }}

{{/*
IVALDI_DATABASE_URL, from its Secret.
*/}}
{{- define "ivaldi.databaseEnv" -}}
- name: IVALDI_DATABASE_URL
  valueFrom:
    secretKeyRef:
      name: {{ required "secrets.databaseURL.secretName is required: a Secret holding the PostgreSQL URL" .Values.secrets.databaseURL.secretName }}
      key: {{ .Values.secrets.databaseURL.key }}
{{- end }}
