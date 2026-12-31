import type { PoolKey } from './worker-pools-api';

/** A service that gives each Session a machine of its own. */
interface Provider {
  value: string;
  label: string;
  hint: string;
  /** Its key under worker.sandbox, and the key there that names the credential's file. */
  section: string;
  keySetting: string;
  /** What the credential is called at the provider. */
  key: string;
}

export const providers: Provider[] = [
  {
    value: 'exe.dev',
    label: 'exe.dev',
    hint: 'Use an account that holds nothing else. Its machines may still reach the internet, so the pool reports that.',
    section: 'exedev',
    keySetting: 'api_token_file',
    key: 'exe.dev API token',
  },
  {
    value: 'boxd',
    label: 'boxd',
    hint: 'Only to try it for now: whether a Session could become root in its own machine there is not settled.',
    section: 'boxd',
    keySetting: 'api_key_file',
    key: 'boxd API key',
  },
];

/** A model service whose key the worker keeps, under the name Agents call it by. */
interface ModelService {
  name: string;
  label: string;
  baseUrl: string;
  header?: string;
}

export const modelServices: ModelService[] = [
  {
    name: 'anthropic',
    label: 'Anthropic',
    baseUrl: 'https://api.anthropic.com',
    header: 'x-api-key',
  },
  {
    name: 'bedrock',
    label: 'Amazon Bedrock (API key, us-east-1)',
    baseUrl: 'https://bedrock-runtime.us-east-1.amazonaws.com',
  },
  { name: 'openai', label: 'OpenAI', baseUrl: 'https://api.openai.com' },
  { name: 'openrouter', label: 'OpenRouter', baseUrl: 'https://openrouter.ai/api' },
];

export interface WorkerChoices {
  controlPlaneUrl: string;
  provider: string;
  modelService: string;
  /** The pool's keys, which the worker reads itself; those need no key file. */
  poolKeys: PoolKey[];
}

/** The two keys a worker needs, less those it reads from the pool's Secret Stores. */
function keyFiles(choices: WorkerChoices) {
  const has = (purpose: PoolKey['purpose']) => choices.poolKeys.some((k) => k.purpose === purpose);
  const provider = providers.find((p) => p.value === choices.provider);
  const model = modelServices.find((m) => m.name === choices.modelService) ?? modelServices[0];
  return {
    provider,
    sandbox: provider && !has('sandbox_provider') ? provider : null,
    model: has('model') ? null : model,
  };
}

const mounted = '/etc/ivaldi-worker';

/**
 * The worker's configuration file: where Ivaldi is, its sandbox provider, and where the keys that
 * the pool doesn't have are kept. A Secret Store the customer runs is read only when it is listed.
 */
export function workerConfig(choices: WorkerChoices): string {
  const { provider, sandbox, model } = keyFiles(choices);
  const addresses = [...new Set(choices.poolKeys.map((k) => k.secret_store.address))].filter(
    Boolean,
  );
  return [
    'worker:',
    `  control_plane_url: ${choices.controlPlaneUrl}`,
    ...(addresses.length > 0
      ? ['  secret_store_addresses:', ...addresses.map((a) => `    - ${a}`)]
      : []),
    ...(model
      ? [
          '  model_credentials:',
          `    ${model.name}:`,
          `      base_url: ${model.baseUrl}`,
          ...(model.header ? [`      header: ${model.header}`] : []),
          `      key_file: ${mounted}/model-key`,
        ]
      : []),
    ...(provider ? ['  sandbox:'] : []),
    ...(sandbox
      ? [`    ${sandbox.section}:`, `      ${sandbox.keySetting}: ${mounted}/sandbox-key`]
      : provider
        ? [`    provider: ${provider.section}`]
        : []),
  ].join('\n');
}

/**
 * Keeps any keys in files only the worker reads, and starts it. Each secret is read at a prompt,
 * so none lands in the shell's history, and a subshell forgets them. The image runs as user
 * 65532; Docker Desktop on a Mac reads the files as the person who runs it.
 */
export function workerCommands(choices: WorkerChoices): string {
  const { sandbox, model } = keyFiles(choices);
  const keys = [
    ...(sandbox ? [{ prompt: sandbox.key, file: 'sandbox-key' }] : []),
    ...(model ? [{ prompt: `${model.label} API key`, file: 'model-key' }] : []),
  ];
  // bash and zsh prompt differently from within read, so printf does it.
  const ask = (prompt: string, variable: string) =>
    `printf '${prompt}: '; read -rs ${variable}; echo`;
  return [
    '(',
    ...(keys.length > 0
      ? [
          'umask 077',
          ...keys.flatMap(({ prompt, file }) => [ask(prompt, 'KEY'), `printf %s "$KEY" > ${file}`]),
          'if [ "$(uname)" = Linux ]; then sudo chown 65532 *-key; fi',
        ]
      : []),
    ask('Enrolment token', 'IVALDI_WORKER_ENROLMENT_TOKEN'),
    'export IVALDI_WORKER_ENROLMENT_TOKEN',
    [
      'docker run -d --name ivaldi-worker --restart unless-stopped --stop-timeout 130',
      '-v ivaldi-worker:/var/lib/ivaldi-worker',
      `-v "$PWD:${mounted}:ro"`,
      '-e IVALDI_WORKER_ENROLMENT_TOKEN',
      `ghcr.io/ivaldibuild/ivaldi:X.Y.Z worker --config ${mounted}/worker.yaml`,
    ].join(' \\\n  '),
    ')',
  ].join('\n');
}
