import { ArtifactKind, Registry, RegistryKind, RuntimeAgentChartSources } from '../../api/models';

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

/** A Cluster whose runtime agent can't fetch charts from a Registry, where, and what fixes it. */
export interface ChartSourceWarning {
  cluster: string;
  environmentIds: string[];
  problem: string;
  fix: string;
}

/**
 * The Clusters whose runtime agents can't fetch charts from a Registry of this kind, each with the
 * Environments it serves. It mirrors the deploy plan's chart_source_supported check, which refuses
 * a Deployment of a chart in a chart repository to a Cluster whose runtime agent doesn't report
 * helm_http; every runtime agent fetches from OCI registries.
 */
export function chartSourceWarnings(
  kind: RegistryKind,
  agents: RuntimeAgentChartSources[],
): ChartSourceWarning[] {
  if (kind === 'oci') {
    return [];
  }
  return agents.flatMap((agent) => {
    const where = { cluster: agent.display_name, environmentIds: agent.environment_ids };
    if (agent.last_reported_at === null) {
      return [
        {
          ...where,
          problem: "its runtime agent hasn't reported yet",
          fix: 'Check that ivaldi-k8s-agent is installed and running there.',
        },
      ];
    }
    if (!agent.chart_sources.includes(kind)) {
      return [
        {
          ...where,
          problem: "its runtime agent can't fetch charts from Helm chart repositories",
          fix: 'Upgrade ivaldi-k8s-agent there.',
        },
      ];
    }
    return [];
  });
}

/** A warning in words, naming its Environments. */
export function chartSourceWarningText(
  warning: ChartSourceWarning,
  environmentName: (id: string) => string,
): string {
  const environments = new Intl.ListFormat('en', { type: 'conjunction' }).format(
    warning.environmentIds.map(environmentName),
  );
  return `${warning.cluster}: Deployments to ${environments} of a chart kept here are refused, because ${warning.problem}. ${warning.fix}`;
}
