import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import Ajv from 'ajv';
import { parse } from 'yaml';
import {
  AgentChoices,
  agentValues,
  customResourceList,
  invalidCustomResources,
  invalidRegistryHosts,
  registryHostList,
  registrySecretCommand,
} from './cluster-guide-values';

/** The agent chart's schema, read from the repository. */
const schema = JSON.parse(
  readFileSync(
    resolve(process.cwd(), '../../deploy/helm/ivaldi-k8s-agent/values.schema.json'),
    'utf8',
  ),
);
const validate = new Ajv({ allErrors: true, strict: false }).compile(schema);

/** Every combination of the step 2 choices that changes the values. */
function combinations(): AgentChoices[] {
  const out: AgentChoices[] = [];
  for (const observeAll of [true, false]) {
    for (const executeNamespaces of [
      '',
      'payments-prod',
      'payments-staging, payments-prod payments-prod',
    ]) {
      for (const [allowRBAC, customResources, customResourceNames] of [
        [false, 'none', ''],
        [true, 'none', ''],
        [
          false,
          'listed',
          'middlewares.traefik.io, ingressroutes.traefik.io certificates.cert-manager.io',
        ],
        [false, 'listed', ''],
        [false, 'all', ''],
      ] as const) {
        for (const authentication of ['bearer', 'kubernetes'] as const) {
          for (const [privateRegistries, privateCA] of [
            [false, false],
            [true, false],
            [false, true],
            [true, true],
          ]) {
            out.push({
              observeAll,
              observeNamespaces: observeAll ? '' : 'reporting, payments-prod',
              executeNamespaces,
              allowRBAC,
              customResources,
              customResourceNames,
              agentNamespace: 'ivaldi-system',
              authentication,
              privateRegistries,
              registryHosts: privateRegistries ? 'charts.example.com, ghcr.io' : '',
              privateCA,
            });
          }
        }
      }
    }
  }
  return out;
}

describe('the guide writes valid ivaldi-k8s-agent values', () => {
  for (const choices of combinations()) {
    it(`for ${JSON.stringify(choices)}`, () => {
      const values = parse(agentValues('https://ivaldi.example.com', choices));
      const valid = validate(values);
      expect(validate.errors ?? []).toEqual([]);
      expect(valid).toBe(true);
    });
  }

  it('allows a plaintext control plane only when it is one', () => {
    const local = parse(agentValues('http://localhost:8660', combinations()[0]));
    expect(local.controlPlane.allowInsecureHTTP).toBe(true);
    expect(validate(local)).toBe(true);
    const remote = parse(agentValues('https://ivaldi.example.com', combinations()[0]));
    expect(remote.controlPlane.allowInsecureHTTP).toBeUndefined();
    expect(validate({ controlPlane: { url: 'http://ivaldi.example.com' } })).toBe(false);
  });

  it('never writes the enrolment token', () => {
    const values = parse(agentValues('https://ivaldi.example.com', combinations()[0]));
    expect(values.enrolment).toEqual({ secretName: 'ivaldi-enrolment' });
  });

  it('names the pull Secret and the CA only when asked for', () => {
    const plain = parse(agentValues('https://ivaldi.example.com', combinations()[0]));
    expect(plain.registry).toBeUndefined();
    const both = combinations().find((c) => c.privateRegistries && c.privateCA)!;
    expect(parse(agentValues('https://ivaldi.example.com', both)).registry).toEqual({
      pullSecret: 'ivaldi-registry',
      caBundle: { configMap: 'ivaldi-registry-ca' },
    });
  });
});

describe('custom resources', () => {
  it('grants the listed ones grouped by API group', () => {
    const choices = {
      ...combinations()[0],
      executeNamespaces: 'staging',
      customResources: 'listed' as const,
      customResourceNames:
        'Middlewares.traefik.io, certificates.cert-manager.io ingressroutes.traefik.io',
    };
    const values = parse(agentValues('https://ivaldi.example.com', choices));
    expect(values.execute.customResources).toEqual([
      { apiGroup: 'traefik.io', resources: ['middlewares', 'ingressroutes'] },
      { apiGroup: 'cert-manager.io', resources: ['certificates'] },
    ]);
    expect(values.execute.allResources).toBeUndefined();
  });

  it('writes neither unless asked for', () => {
    const values = parse(agentValues('https://ivaldi.example.com', combinations()[0]));
    expect(values.execute.customResources).toBeUndefined();
    expect(values.execute.allResources).toBeUndefined();
  });

  it('refuses anything but resource.group', () => {
    expect(
      invalidCustomResources(
        customResourceList(
          'middlewares.traefik.io, pods, *.traefik.io, deployments.apps, a:b.example.com',
        ),
      ),
    ).toEqual(['pods', '*.traefik.io', 'deployments.apps', 'a:b.example.com']);
  });
});

describe('registry hosts', () => {
  it('takes hosts as a Registry address shows them', () => {
    expect(registryHostList('https://charts.example.com/, ghcr.io registry.local:5000')).toEqual([
      'charts.example.com',
      'ghcr.io',
      'registry.local:5000',
    ]);
  });

  it('refuses anything that is not a host', () => {
    expect(
      invalidRegistryHosts(['charts.example.com', 'ghcr.io/acme', 'a"b', 'x:port', '$(id)']),
    ).toEqual(['ghcr.io/acme', 'a"b', 'x:port', '$(id)']);
  });

  it('reads each login at a prompt rather than from the command line', () => {
    const command = registrySecretCommand('ivaldi-system', ['charts.example.com', 'ghcr.io']);
    expect(command).toContain('read -rs IVALDI_REGISTRY_PASSWORD_1  # charts.example.com password');
    expect(command).toContain('read -rs IVALDI_REGISTRY_PASSWORD_2  # ghcr.io password');
    expect(command).toContain(
      'unset IVALDI_REGISTRY_USER_1 IVALDI_REGISTRY_PASSWORD_1 IVALDI_REGISTRY_USER_2 IVALDI_REGISTRY_PASSWORD_2',
    );
  });
});
