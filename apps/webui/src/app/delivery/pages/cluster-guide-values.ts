/**
 * The ivaldi-k8s-agent chart's values the cluster onboarding guide writes, from
 * the person's choices in step 2 and what the control plane reports. A test
 * checks every combination against the chart's values.schema.json, so a
 * chart change that breaks the guide fails CI.
 */

/** What the person chose in step 2. */
export interface AgentChoices {
  observeAll: boolean;
  observeNamespaces: string;
  executeNamespaces: string;
  allowRBAC: boolean;
  /**
   * Custom resources charts may create there, beyond what edit and admin
   * grant: none, the ones in customResourceNames, or every resource type.
   */
  customResources: CustomResourceAccess;
  /** For listed: resources as resource.group, comma- or space-separated. */
  customResourceNames: string;
  agentNamespace: string;
  authentication: 'bearer' | 'kubernetes';
  /** Charts come from registries or chart repositories that need a login. */
  privateRegistries: boolean;
  /** The hosts that need one, comma- or space-separated. */
  registryHosts: string;
  /** Those registries' certificates are signed by a private CA. */
  privateCA: boolean;
}

export type CustomResourceAccess = 'none' | 'listed' | 'all';

/** The Secrets and ConfigMap the guide's commands create and the chart reads. */
export const enrolmentSecretName = 'ivaldi-enrolment';
export const registrySecretName = 'ivaldi-registry';
export const registryCAConfigMapName = 'ivaldi-registry-ca';

/**
 * A registry host, with an optional port, as the runtime agent matches it
 * against a chart's address. It also keeps the host safe to put in the
 * commands' shell strings and JSON.
 */
const registryHostPattern =
  /^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)*(?::[0-9]{1,5})?$/;

/** Splits a comma- or space-separated list of namespaces. */
export function namespaceList(value: string): string[] {
  return [
    ...new Set(
      value
        .split(/[\s,]+/)
        .map((v) => v.trim())
        .filter(Boolean),
    ),
  ];
}

/**
 * A custom resource as resource.group, such as middlewares.traefik.io, the
 * form kubectl and Kubernetes' errors use. The group has a dot, as every
 * custom resource's does, which keeps out the core group and wildcards; the
 * chart's values.schema.json checks the same.
 */
const customResourcePattern =
  /^[a-z0-9](?:[-a-z0-9]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[-a-z0-9]*[a-z0-9])?){2,}$/;

/** Splits a comma- or space-separated list of custom resources. */
export function customResourceList(value: string): string[] {
  return namespaceList(value.toLowerCase());
}

/** The names in customResourceList that are not resource.group. */
export function invalidCustomResources(names: string[]): string[] {
  return names.filter(
    (name) => !customResourcePattern.test(name) || name.slice(name.indexOf('.') + 1).length > 253,
  );
}

/**
 * The chart's execute.customResources from names that passed
 * invalidCustomResources: one entry per API group, in the order given.
 */
export function customResourceRules(names: string[]): { apiGroup: string; resources: string[] }[] {
  const groups = new Map<string, string[]>();
  for (const name of names) {
    const dot = name.indexOf('.');
    const apiGroup = name.slice(dot + 1);
    groups.set(apiGroup, [...(groups.get(apiGroup) ?? []), name.slice(0, dot)]);
  }
  return [...groups].map(([apiGroup, resources]) => ({ apiGroup, resources }));
}

/**
 * The hosts that need a login, without any scheme or trailing slash someone
 * pasted from the Registry's address.
 */
export function registryHostList(value: string): string[] {
  return [
    ...new Set(
      value
        .split(/[\s,]+/)
        .map((v) =>
          v
            .trim()
            .replace(/^https?:\/\//, '')
            .replace(/\/+$/, ''),
        )
        .filter(Boolean),
    ),
  ];
}

/** The hosts in registryHostList that are not registry hosts. */
export function invalidRegistryHosts(hosts: string[]): string[] {
  return hosts.filter((host) => !registryHostPattern.test(host));
}

/**
 * Creates the pull Secret the runtime agent reads chart credentials from, one
 * entry per host. Each username and password is read from a prompt, so none
 * lands in the shell's history, and goes into the JSON base64-encoded as
 * `auth`, so a password with quotes or backslashes cannot break it. The hosts
 * must have passed invalidRegistryHosts.
 */
export function registrySecretCommand(namespace: string, hosts: string[]): string {
  const prompts = hosts.flatMap((host, i) => [
    `read -r IVALDI_REGISTRY_USER_${i + 1}  # ${host} username, then Enter`,
    `read -rs IVALDI_REGISTRY_PASSWORD_${i + 1}  # ${host} password, then Enter`,
  ]);
  const auths = hosts
    .map(
      (host, i) =>
        `\\"${host}\\":{\\"auth\\":\\"$(printf '%s:%s' "$IVALDI_REGISTRY_USER_${i + 1}" "$IVALDI_REGISTRY_PASSWORD_${i + 1}" | base64 | tr -d '\\n')\\"}`,
    )
    .join(',');
  const variables = hosts.flatMap((_, i) => [
    `IVALDI_REGISTRY_USER_${i + 1}`,
    `IVALDI_REGISTRY_PASSWORD_${i + 1}`,
  ]);
  return [
    ...prompts,
    `kubectl -n ${namespace} create secret generic ${registrySecretName} --type=kubernetes.io/dockerconfigjson --from-literal=.dockerconfigjson="{\\"auths\\":{${auths}}}" --dry-run=client -o yaml | kubectl apply -f -`,
    `unset ${variables.join(' ')}`,
  ].join('\n');
}

/** Puts the private CA's PEM bundle in the ConfigMap the chart mounts. */
export function registryCACommand(namespace: string): string {
  return `kubectl -n ${namespace} create configmap ${registryCAConfigMapName} --from-file=ca.crt=./ca.pem --dry-run=client -o yaml | kubectl apply -f -  # ca.pem: your CA's PEM bundle`;
}

/**
 * The values.yaml for the chart. It never holds the enrolment token: the
 * guide puts that in a Secret the person creates with kubectl.
 */
export function agentValues(serverURL: string, c: AgentChoices): string {
  const observe = c.observeAll ? [] : namespaceList(c.observeNamespaces);
  const execute = namespaceList(c.executeNamespaces);
  const lines = [
    'controlPlane:',
    `  url: ${serverURL}`,
    // The runtime agent refuses a plaintext control plane unless told otherwise,
    // which only a local control plane should need.
    ...(serverURL.startsWith('http://') ? ['  allowInsecureHTTP: true'] : []),
    'agent:',
    `  authentication: ${c.authentication}`,
    'enrolment:',
    `  secretName: ${enrolmentSecretName}`,
    'state:',
    '  secretName: ivaldi-state',
    'fingerprint:',
    '  secretName: ivaldi-fingerprint-key',
    'observe:',
    namespaces('  ', observe),
    'execute:',
    namespaces('  ', execute),
    `  allowRBAC: ${c.allowRBAC}`,
    ...customResources(c),
    ...registry(c),
  ];
  return `${lines.join('\n')}\n`;
}

/** What execute grants beyond edit or admin, only when asked for. */
function customResources(c: AgentChoices): string[] {
  if (c.customResources === 'all') {
    return ['  allResources: true'];
  }
  const rules =
    c.customResources === 'listed'
      ? customResourceRules(customResourceList(c.customResourceNames))
      : [];
  if (rules.length === 0) {
    return [];
  }
  return [
    '  customResources:',
    ...rules.flatMap((r) => [
      `    - apiGroup: ${r.apiGroup}`,
      `      resources: [${r.resources.join(', ')}]`,
    ]),
  ];
}

/** The registry block, only when the person asked for credentials or a CA. */
function registry(c: AgentChoices): string[] {
  const pullSecret = c.privateRegistries && registryHostList(c.registryHosts).length > 0;
  if (!pullSecret && !c.privateCA) {
    return [];
  }
  return [
    'registry:',
    ...(pullSecret ? [`  pullSecret: ${registrySecretName}`] : []),
    ...(c.privateCA ? ['  caBundle:', `    configMap: ${registryCAConfigMapName}`] : []),
  ];
}

function namespaces(indent: string, values: string[]): string {
  if (values.length === 0) {
    return `${indent}namespaces: []`;
  }
  return `${indent}namespaces:\n${values.map((v) => `${indent}  - ${v}`).join('\n')}`;
}
