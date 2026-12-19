import { Artifact, Registry } from '../../api/models';
import {
  holds,
  locate,
  nameProblem,
  pathPart,
  pathProblem,
  registryPrefix,
  suggestedName,
} from './artifact-kinds';

const registry = (changes: Partial<Registry>): Registry => ({
  id: 'reg_ghcr',
  organization_id: 'org_1',
  workspace_id: 'wsp_1',
  slug: 'ghcr',
  display_name: 'GHCR',
  kind: 'oci',
  url: 'https://ghcr.io',
  credential_ref: null,
  lookup_from: 'control_plane',
  lookup_pool: null,
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z',
  deleted_at: null,
  ...changes,
});
const ghcr = registry({});
const charts = registry({
  id: 'reg_charts',
  display_name: 'Charts',
  kind: 'helm_http',
  url: 'https://charts.example.com/acme',
});

const artifact = (changes: Partial<Artifact>): Artifact =>
  ({
    id: 'art_1',
    name: 'api',
    artifact_kind: 'container_image',
    artifact_name: 'ghcr.io/acme/api',
    registry_id: null,
    required: true,
    source: 'declared',
    archived_at: null,
    ...changes,
  }) as Artifact;

describe('artifact kinds', () => {
  it('keeps chart repositories to charts', () => {
    expect(holds(ghcr, 'binary')).toBe(true);
    expect(holds(charts, 'helm_chart')).toBe(true);
    expect(holds(charts, 'container_image')).toBe(false);
  });

  it('prefixes names with the Registry address', () => {
    expect(registryPrefix(ghcr)).toBe('ghcr.io/');
    expect(registryPrefix(registry({ url: 'https://registry.example.com:5000/team/' }))).toBe(
      'registry.example.com:5000/team/',
    );
    expect(registryPrefix(registry({ url: 'https://registry-1.docker.io' }))).toBe('docker.io/');
    expect(registryPrefix(charts)).toBe('charts.example.com/acme/');
  });

  it('takes the path from a pasted reference', () => {
    expect(pathPart(' oci://ghcr.io/acme/api ', 'ghcr.io/')).toBe('acme/api');
    expect(pathPart('acme/api', 'ghcr.io/')).toBe('acme/api');
  });

  it('checks the path as the Registry needs it', () => {
    expect(pathProblem('acme/payments-api', ghcr)).toBeNull();
    expect(pathProblem('', ghcr)).toContain('Give the repository');
    expect(pathProblem('acme/api:1.4.0', ghcr)).toContain('tag or digest');
    expect(pathProblem('acme/api@sha256:4f2a', ghcr)).toContain('tag or digest');
    expect(pathProblem('Acme/API', ghcr)).toBe('OCI repositories are lowercase.');
    expect(pathProblem('acme//api', ghcr)).toContain('lowercase letters and digits');
    expect(pathProblem('payments-api', charts)).toBeNull();
    expect(pathProblem('acme/payments-api', charts)).toContain('without slashes');
  });

  it('suggests and checks names', () => {
    expect(suggestedName('acme/Payments_API')).toBe('payments-api');
    expect(suggestedName('')).toBe('');
    expect(nameProblem('payments-api')).toBeNull();
    expect(nameProblem('Payments')).toContain('lowercase');
  });

  it('finds where an existing artifact is published', () => {
    expect(locate(artifact({ registry_id: 'reg_ghcr' }), [ghcr, charts])).toEqual({
      registry: ghcr,
      path: 'acme/api',
    });
    // One with no Registry is matched to the one whose address its name starts with.
    const acme = registry({ id: 'reg_acme', url: 'https://ghcr.io/acme' });
    expect(locate(artifact({}), [ghcr, acme])).toEqual({ registry: acme, path: 'api' });
    expect(locate(artifact({ artifact_name: 'quay.io/acme/api' }), [ghcr])).toEqual({
      registry: null,
      path: '',
    });
    // A chart repository never holds an image.
    expect(locate(artifact({ artifact_name: 'charts.example.com/acme/api' }), [charts])).toEqual({
      registry: null,
      path: '',
    });
  });
});
