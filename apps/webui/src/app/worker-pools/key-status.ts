import type { SecretStore } from '../api/models';
import { credentialFields } from '../delivery/secret-stores/store-access';
import type { PoolKey, PoolKeyList, Worker } from './worker-pools-api';

/** Whether the connected workers have one of the pool's keys. */
export interface KeyStatus {
  state: 'read' | 'waiting' | 'problem' | 'no-worker';
  text: string;
  /** What to know about single workers, such as why one couldn't read the key. */
  notes: string[];
}

export function keyStatus(key: PoolKey, list: PoolKeyList, workers: Worker[]): KeyStatus {
  const online = workers.filter((w) => w.online);
  if (online.length === 0) {
    return { state: 'no-worker', text: 'No worker is connected to read it yet.', notes: [] };
  }
  const notes: string[] = [];
  let read = 0;
  let waiting = 0;
  let failed = 0;
  for (const worker of online) {
    const name = worker.display_name;
    const report = worker.pool_keys;
    const status = report?.keys.find((k) => k.purpose === key.purpose && k.name === key.name);
    if (!report) {
      failed++;
      notes.push(`${name} is too old to read keys from a Secret Store. Update it.`);
    } else if (status?.source === 'aws_iam') {
      read++;
      notes.push(`${name} uses its AWS identity instead.`);
    } else if (status?.source === 'file') {
      read++;
      notes.push(`${name} uses a key file on its machine instead.`);
    } else if (report.revision !== list.revision || !status) {
      // It reports the change once it has read the keys again.
      waiting++;
    } else if (!status.ready) {
      failed++;
      notes.push(`${name} couldn’t read it: ${status.problem ?? 'it gave no reason'}.`);
    } else {
      read++;
      if (status.problem) {
        notes.push(`${name} keeps the key it read before: ${status.problem}.`);
      }
    }
  }
  if (failed > 0) {
    const text =
      read > 0
        ? 'Some workers don’t have it. They try again every few minutes.'
        : failed > 1
          ? 'No worker has it. They try again every few minutes.'
          : 'The worker doesn’t have it. It tries again every few minutes.';
    return { state: 'problem', text, notes };
  }
  if (waiting > 0) {
    return { state: 'waiting', text: 'Waiting for a worker to read it…', notes };
  }
  const text = read === 1 ? 'The worker has it.' : `All ${read} workers have it.`;
  return { state: 'read', text, notes };
}

/** Why the pool's workers can't read keys from the store, or null when they can. */
export function storeRefusal(
  store: SecretStore,
  canManage: boolean,
  federated: boolean,
): string | null {
  if (store.kind === 'kubernetes') {
    return 'only a Cluster’s runtime agent can read it';
  }
  if (store.access.mode === 'runtime_agent') {
    return 'only runtime agents can open it';
  }
  if (store.access.mode === 'federated' && !federated) {
    return 'this installation has no federation keys';
  }
  if (
    store.access.mode === 'brokered' &&
    credentialFields(store.kind).length > 0 &&
    !store.credential_set_at
  ) {
    return 'it has no minting credential yet';
  }
  return canManage ? null : 'you can’t manage it';
}

/** The subject of the JWTs a federated store is opened with for the pool's workers. */
export function poolSubject(store: SecretStore, poolId: string): string {
  return `org:${store.organization_id}:store:${store.id}:pool:${poolId}`;
}
