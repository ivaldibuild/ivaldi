import { workerCommands, workerConfig } from './worker-config';
import type { PoolKey } from './worker-pools-api';

const choices = {
  controlPlaneUrl: 'https://ivaldi.example.com',
  provider: 'exe.dev',
  modelService: 'openai',
};
const key = (purpose: PoolKey['purpose'], address = '') =>
  ({ purpose, secret_store: { address } }) as PoolKey;

describe('workerConfig', () => {
  it('keeps both keys in files when the pool has none', () => {
    const config = workerConfig({ ...choices, poolKeys: [] });
    expect(config).toContain('key_file: /etc/ivaldi-worker/model-key');
    expect(config).toContain('api_token_file: /etc/ivaldi-worker/sandbox-key');
    expect(workerCommands({ ...choices, poolKeys: [] })).toContain('chown');
  });

  it('asks for no key that the pool has', () => {
    const vault = 'https://vault.example.com';
    const poolKeys = [key('sandbox_provider', vault), key('model', vault), key('model')];
    expect(workerConfig({ ...choices, poolKeys })).toBe(
      [
        'worker:',
        '  control_plane_url: https://ivaldi.example.com',
        '  secret_store_addresses:',
        '    - https://vault.example.com',
        '  sandbox:',
        '    provider: exedev',
      ].join('\n'),
    );
    const commands = workerCommands({ ...choices, poolKeys });
    expect(commands).not.toContain('KEY');
    expect(commands).toContain('Enrolment token');
  });
});
