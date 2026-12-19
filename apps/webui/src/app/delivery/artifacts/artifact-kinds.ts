import { Artifact, ArtifactKind, Registry } from '../../api/models';
import { chartNamePattern, chartNamePrefix } from '../registries/registry-kinds';

/** The kinds of artifact, each with what it is for and its icon. */
export const artifactKinds: {
  value: ArtifactKind;
  label: string;
  description: string;
  icon: string;
}[] = [
  {
    value: 'container_image',
    label: 'Container image',
    description: 'An OCI image your workloads run, such as an API or a worker.',
    icon: 'lucideContainer',
  },
  {
    value: 'helm_chart',
    label: 'Helm chart',
    description: 'The chart the runtime agent applies on each Target.',
    icon: 'lucideShipWheel',
  },
  {
    value: 'archive',
    label: 'Archive',
    description: 'A tarball or zip pushed to an OCI registry, such as static files.',
    icon: 'lucideArchive',
  },
  {
    value: 'binary',
    label: 'Binary',
    description: 'One executable file pushed to an OCI registry, such as a CLI.',
    icon: 'lucideBinary',
  },
];

export function artifactKindLabel(kind: ArtifactKind): string {
  return artifactKinds.find((k) => k.value === kind)?.label ?? kind;
}

/**
 * Whether a Registry can hold an artifact of this kind. It mirrors the control plane's
 * `delivery.CheckArtifactRegistry`: an OCI registry holds anything, a Helm chart repository only
 * charts.
 */
export function holds(registry: Registry, kind: ArtifactKind): boolean {
  return registry.kind === 'oci' || kind === 'helm_chart';
}

/** Docker Hub's API addresses, whose images are named docker.io/… */
const dockerHubHosts = new Set([
  'registry-1.docker.io',
  'index.docker.io',
  'registry.hub.docker.com',
]);

/**
 * What every published name in a Registry starts with: its address without the scheme, such as
 * ghcr.io/ or charts.example.com/acme/. The control plane requires it of a chart repository's
 * charts; for an OCI registry, the web app builds names with it so they match where Builds are
 * pulled from.
 */
export function registryPrefix(registry: Registry): string {
  if (registry.kind === 'helm_http') {
    return chartNamePrefix(registry.url);
  }
  const [host, ...path] = registry.url
    .replace(/^https?:\/\//, '')
    .replace(/\/+$/, '')
    .split('/');
  const name = dockerHubHosts.has(host.toLowerCase()) ? 'docker.io' : host;
  return [name, ...path].join('/') + '/';
}

/**
 * The part of a published name a person gives, from what they typed or pasted: without a scheme
 * such as oci://, or the Registry's prefix.
 */
export function pathPart(input: string, prefix: string): string {
  const value = input.trim().replace(/^[a-z][a-z0-9+.-]*:\/\//i, '');
  return (value.startsWith(prefix) ? value.slice(prefix.length) : value).replace(/^\/+/, '');
}

/** An OCI repository's path, as the distribution spec allows it. */
const repositoryPattern =
  /^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*(?:\/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)*$/;

/** The control plane's limit on a published name. */
const maxPublishedName = 512;

/** Why `path` can't name an artifact in the Registry, or null when it can. */
export function pathProblem(path: string, registry: Registry): string | null {
  const chart = registry.kind === 'helm_http';
  if (!path) {
    return chart
      ? "Give the chart's name, such as payments-api."
      : 'Give the repository, such as acme/payments-api.';
  }
  if (path.includes('@') || /:[^/]*$/.test(path)) {
    return 'Leave out the tag or digest: each Build names its own.';
  }
  if (chart) {
    if (path.includes('/')) {
      return 'A chart repository lists charts by name alone, without slashes.';
    }
    if (!chartNamePattern.test(path)) {
      return "A chart's name is letters, digits, dots, underscores, and hyphens.";
    }
  } else if (!repositoryPattern.test(path)) {
    return path !== path.toLowerCase()
      ? 'OCI repositories are lowercase.'
      : 'Use lowercase letters and digits, joined by dots, underscores, or hyphens, with / between parts.';
  }
  if (registryPrefix(registry).length + path.length > maxPublishedName) {
    return `The published name can be at most ${maxPublishedName} characters.`;
  }
  return null;
}

/** An artifact's name within its Application, as the control plane allows it. */
const namePattern = /^[a-z0-9]+(-[a-z0-9]+)*$/;
const maxName = 63;

/** Why `name` can't name an artifact, or null when it can. */
export function nameProblem(name: string): string | null {
  if (!name) {
    return 'Name the artifact, such as api or chart.';
  }
  if (name.length > maxName || !namePattern.test(name)) {
    return `Use lowercase letters, digits, and single hyphens, at most ${maxName} characters.`;
  }
  return null;
}

/** A name for an artifact from its path: the path's last part as a slug, such as payments-api. */
export function suggestedName(path: string): string {
  const last = path.split('/').filter(Boolean).pop() ?? '';
  return last
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .slice(0, maxName)
    .replace(/^-+|-+$/g, '');
}

/**
 * The Registry an artifact's published name is in, and the rest of the name. That is its own
 * Registry, or for one that names none, the Registry whose prefix its name starts with, the
 * longest first, so editing it can put it in one. The path is empty when the name doesn't start
 * with the Registry's prefix.
 */
export function locate(
  artifact: Artifact,
  registries: Registry[],
): { registry: Registry | null; path: string } {
  const own = artifact.registry_id
    ? registries.find((r) => r.id === artifact.registry_id)
    : undefined;
  const candidates = own
    ? [own]
    : registries.filter((r) => r.deleted_at === null && holds(r, artifact.artifact_kind));
  const matches = candidates
    .map((registry) => ({ registry, prefix: registryPrefix(registry) }))
    .filter(({ prefix }) => artifact.artifact_name.startsWith(prefix))
    .sort((a, b) => b.prefix.length - a.prefix.length);
  if (matches.length > 0) {
    const { registry, prefix } = matches[0];
    return { registry, path: artifact.artifact_name.slice(prefix.length) };
  }
  return { registry: own ?? null, path: '' };
}
