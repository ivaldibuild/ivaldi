import {
  Component,
  computed,
  DestroyRef,
  effect,
  ElementRef,
  inject,
  input,
  signal,
  untracked,
  viewChild,
} from '@angular/core';
import { ApiError } from '../../api/api-client';
import { DeploymentLogLine, DeploymentStatus } from '../../api/models';
import { DeliveryApi } from '../delivery-api';

/** How often the log of a Deployment that is applying is looked at again. */
export const logRefreshMs = 2000;

/** The most lines one read returns, as the control plane pages them by default. */
const pageSize = 500;

/** The most pages one look reads, so a very long log can't keep the page busy. */
const maxPagesPerLook = 20;

const timeOfDay = new Intl.DateTimeFormat('en-GB', {
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
});

const levelLabels = { debug: 'DEBUG', info: 'INFO', warn: 'WARN', error: 'ERROR' } as const;

/**
 * The log the runtime agent kept while it applied a Deployment: what it fetched, how Helm went,
 * and why it failed, with secret values masked. While the Deployment is applying it reads the
 * new lines every few seconds, and once more when it stops, so the log ends whole.
 */
@Component({
  selector: 'app-deployment-log',
  templateUrl: './deployment-log.html',
})
export class DeploymentLogPanel {
  private readonly api = inject(DeliveryApi);

  readonly deploymentId = input.required<string>();
  readonly status = input.required<DeploymentStatus>();
  /** An observed Deployment was applied by another tool and has no log. */
  readonly observed = input(false);

  private readonly lines = signal<DeploymentLogLine[]>([]);
  private next = 0;
  private reading = false;
  private readAgain = false;
  protected readonly loaded = signal(false);
  protected readonly failure = signal<string | null>(null);
  protected readonly showDebug = signal(false);

  private readonly scroller = viewChild<ElementRef<HTMLElement>>('scroller');

  protected readonly applying = computed(() => this.status() === 'applying');
  protected readonly notStarted = computed(() =>
    ['pending', 'awaiting_approval', 'rejected', 'cancelled'].includes(this.status()),
  );

  protected readonly debugCount = computed(
    () => this.lines().filter((l) => l.level === 'debug').length,
  );

  protected readonly shown = computed(() =>
    this.lines()
      .filter((l) => this.showDebug() || l.level !== 'debug')
      .map((l) => ({
        position: l.position,
        level: l.level,
        label: levelLabels[l.level],
        time: timeOfDay.format(new Date(l.logged_at)),
        message: l.message,
        fields: fields(l.attributes),
      })),
  );

  constructor() {
    let timer: ReturnType<typeof setTimeout> | undefined;
    let shownFor = '';
    // Read from the start for each Deployment, then again while it applies, and once more when it
    // stops applying.
    effect(() => {
      const id = this.deploymentId();
      const applying = this.applying();
      clearTimeout(timer);
      if (this.observed() || this.notStarted()) {
        return;
      }
      untracked(() => {
        if (id !== shownFor) {
          shownFor = id;
          this.lines.set([]);
          this.next = 0;
          this.loaded.set(false);
        }
        const look = async () => {
          await this.read();
          if (applying && this.deploymentId() === id && this.applying()) {
            timer = setTimeout(look, logRefreshMs);
          }
        };
        void look();
      });
    });
    inject(DestroyRef).onDestroy(() => clearTimeout(timer));
  }

  /**
   * Reads the lines after the last one shown, a page at a time. A read asked for while one is under
   * way runs after it, so the read made when the Deployment stops applying is never lost.
   */
  private async read(): Promise<void> {
    if (this.reading) {
      this.readAgain = true;
      return;
    }
    this.reading = true;
    try {
      do {
        this.readAgain = false;
        await this.readPages(this.deploymentId());
      } while (this.readAgain);
    } finally {
      this.reading = false;
      this.loaded.set(true);
    }
  }

  private async readPages(id: string): Promise<void> {
    try {
      for (let pages = 0; pages < maxPagesPerLook; pages++) {
        const page = await this.api.deploymentLog(id, this.next);
        if (this.deploymentId() !== id) {
          return;
        }
        this.failure.set(null);
        if (page.lines.length > 0) {
          const atBottom = this.atBottom();
          this.lines.update((lines) => [...lines, ...page.lines]);
          if (atBottom) {
            queueMicrotask(() => this.scrollToBottom());
          }
        }
        this.next = page.next;
        if (page.lines.length < pageSize) {
          break;
        }
      }
    } catch (e) {
      this.failure.set(e instanceof ApiError ? e.message : 'Something went wrong.');
    }
  }

  private atBottom(): boolean {
    const el = this.scroller()?.nativeElement;
    return !el || el.scrollHeight - el.scrollTop - el.clientHeight < 24;
  }

  private scrollToBottom(): void {
    const el = this.scroller()?.nativeElement;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }

  protected toggleDebug(event: Event): void {
    this.showDebug.set((event.target as HTMLInputElement).checked);
  }
}

/** A line's attributes as `key=value` pairs, in the order the runtime agent sent them. */
function fields(attributes: unknown): string {
  if (!attributes || typeof attributes !== 'object') {
    return '';
  }
  return Object.entries(attributes as Record<string, unknown>)
    .map(([key, value]) => `${key}=${typeof value === 'string' ? value : JSON.stringify(value)}`)
    .join(' ');
}
