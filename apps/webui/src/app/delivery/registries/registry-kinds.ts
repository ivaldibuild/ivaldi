import { ArtifactKind, Registry, RegistryKind } from '../../api/models';

/** The kinds of Registry, with what each holds and an example address. */
export const registryKinds: {
  value: RegistryKind;
  label: string;
  hint: string;
  placeholder: string;
}[] = [
  {
    value: 'oci',
    label: 'OCI registry',
    hint: 'Container images, and Helm charts pushed with helm push, such as GHCR, ECR, or Harbor.',
    placeholder: 'https://ghcr.io',
  },
  {
    value: 'helm_http',
    label: 'Helm chart repository',
    hint: 'A classic repository that serves an index.yaml, such as ChartMuseum. It holds Helm charts only.',
    placeholder: 'https://charts.example.com/acme',
  },
];

export function registryKindLabel(kind: RegistryKind): string {
  return registryKinds.find((k) => k.value === kind)?.label ?? kind;
}

/** What a chart's published name starts with in a chart repository: its address without the scheme. */
export function chartNamePrefix(url: string): string {
  return url.replace(/^https?:\/\//, '').replace(/\/+$/, '') + '/';
}

/** A chart's name in a repository's index, as the control plane allows it. */
const chartName = /^[A-Za-z0-9][A-Za-z0-9._-]{0,249}$/;

/**
 * Why an artifact can't be kept in a Registry, or null when it can. It mirrors the control
 * plane's `delivery.CheckArtifactRegistry`: anything may be in an OCI registry, while a chart
 * repository holds only charts, each named for the repository, such as
 * charts.example.com/acme/api.
 */
export function artifactRefusal(
  kind: ArtifactKind,
  publishedAs: string,
  registry: Registry,
): string | null {
  if (registry.kind !== 'helm_http') {
    return null;
  }
  if (kind !== 'helm_chart') {
    return `${registry.display_name} is a Helm chart repository, so it holds only Helm charts.`;
  }
  const prefix = chartNamePrefix(registry.url);
  const chart = publishedAs.startsWith(prefix) ? publishedAs.slice(prefix.length) : '';
  if (!chartName.test(chart)) {
    return `A chart in ${registry.display_name} is published as ${prefix}<chart>, such as ${prefix}api.`;
  }
  return null;
}
