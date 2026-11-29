import { Component, computed, input } from '@angular/core';
import { ResolvedVariable, VariableChanges } from '../../api/models';

/** One variable that changes, as a table row shows it. */
interface Row {
  name: string;
  before: string;
  after: string;
  /** Where the value is written, when that changes too. */
  moved: string | null;
}

/**
 * How a Deployment's variables differ from what its Target runs with, for the deploy page and
 * approvals. Text values are shown as they are and secrets as references, never values.
 */
@Component({
  selector: 'app-variable-changes',
  template: `
    <p class="text-sm">{{ lead() }}</p>
    @if (rows().length > 0) {
      <div class="border-border relative overflow-x-auto border">
        <table class="w-full min-w-120 border-collapse text-sm">
          <caption class="sr-only">
            {{
              caption()
            }}
          </caption>
          <thead>
            <tr class="text-muted-foreground text-left">
              <th scope="col" class="border-border border-b px-4 py-2 font-semibold">Variable</th>
              @if (compared()) {
                <th scope="col" class="border-border border-b px-4 py-2 font-semibold">Now</th>
              }
              <th scope="col" class="border-border border-b px-4 py-2 font-semibold">
                {{ compared() ? 'After' : 'Gets' }}
              </th>
            </tr>
          </thead>
          <tbody>
            @for (row of rows(); track row.name) {
              <tr class="border-border border-b last:border-b-0">
                <th scope="row" class="px-4 py-2 text-left font-normal">
                  {{ row.name }}
                  @if (row.moved) {
                    <span class="text-muted-foreground block text-[13px]">{{ row.moved }}</span>
                  }
                </th>
                @if (compared()) {
                  <td class="px-4 py-2 break-all">{{ row.before }}</td>
                }
                <td class="px-4 py-2 break-all">{{ row.after }}</td>
              </tr>
            }
          </tbody>
        </table>
      </div>
    }
  `,
})
export class VariableChangesList {
  readonly changes = input.required<VariableChanges>();

  /** Whether there is something the Target runs with to compare against. */
  protected readonly compared = computed(() => this.changes().against === 'deployment');

  protected readonly lead = computed(() => {
    const { against, changes } = this.changes();
    switch (against) {
      case 'deployment':
        return changes.length === 0
          ? 'Its variables are the same as what the Target runs with.'
          : 'These variables change from what the Target runs with.';
      case 'nothing':
        return changes.length === 0
          ? 'Nothing runs on the Target yet, and it gets no variables.'
          : 'Nothing runs on the Target yet, so it gets every variable below.';
      default:
        return changes.length === 0
          ? 'What runs on the Target was deployed outside Ivaldi, and this gets no variables.'
          : 'What runs on the Target was deployed outside Ivaldi, so what it runs with isn’t known. It gets every variable below.';
    }
  });

  protected readonly caption = computed(() =>
    this.compared() ? 'Variables that change, now and after' : 'Variables it gets',
  );

  protected readonly rows = computed<Row[]>(() =>
    this.changes().changes.map((change) => {
      const before = change.before?.values_path ?? null;
      const after = change.after?.values_path ?? null;
      return {
        name: change.name,
        before: describe(change.before, 'Not set'),
        after: describe(change.after, 'Removed'),
        moved:
          change.before && change.after && before !== after
            ? `Written to ${before ?? 'no values path'}, then ${after ?? 'no values path'}`
            : null,
      };
    }),
  );
}

/** A variable's winning value in words: a text value, or where its secret is read. */
function describe(variable: ResolvedVariable | null, none: string): string {
  const winner = variable?.winner;
  if (!winner) {
    return none;
  }
  const secret = winner.secret;
  if (!secret) {
    return winner.value;
  }
  let where = `Secret at ${secret.path}`;
  if (secret.field) {
    where += `, field ${secret.field}`;
  }
  return secret.version ? `${where}, version ${secret.version}` : where;
}
