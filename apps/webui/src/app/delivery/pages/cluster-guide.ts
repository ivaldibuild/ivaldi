import {
  Component,
  computed,
  DestroyRef,
  effect,
  inject,
  input,
  linkedSignal,
  OnInit,
  output,
  signal,
} from '@angular/core';
import { DayAndTimePipe } from '../../shared/dates';
import { form, FormField, maxLength, pattern, required, submit } from '@angular/forms/signals';
import { Router } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucideCheck,
  lucideCircleCheck,
  lucideCopy,
  lucideInfo,
  lucideServer,
  lucideX,
} from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../../api/api-client';
import { RuntimeAgentStatus, Cluster, Environment, IssuedEnrolment } from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import { ClustersApi } from '../clusters-api';
import { DeliveryApi, slugify } from '../delivery-api';
import { slugPattern } from './new-project-page';
import {
  AgentChoices,
  agentValues,
  CustomResourceAccess,
  customResourceList,
  enrolmentSecretName,
  invalidCustomResources,
  invalidRegistryHosts,
  namespaceList,
  registryCACommand,
  registryHostList,
  registrySecretCommand,
  registrySecretName,
} from './cluster-guide-values';

const emptyCluster = { display_name: '', slug: '' };
const dnsLabel = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
/** How often step 4 polls the runtime agent's status. */
const pollMs = 3000;
/** How long a step may make no progress before the guide offers help. */
const stallMs = 2 * 60 * 1000;

/**
 * The guided path from "I have a cluster" to "Ivaldi sees it": name the
 * Cluster, choose what the runtime agent may do, install the chart, wait for the
 * first heartbeat, and add Targets. It is the first-run setup's cluster step
 * and the Clusters pages' connect and re-enrol flow.
 */
@Component({
  selector: 'app-cluster-guide',
  imports: [
    DayAndTimePipe,
    FormField,
    NgIcon,
    HlmAlertImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmInputImports,
    HlmSpinnerImports,
  ],
  providers: [
    provideIcons({ lucideCheck, lucideCircleCheck, lucideCopy, lucideInfo, lucideServer, lucideX }),
  ],
  templateUrl: './cluster-guide.html',
})
export class ClusterGuide implements OnInit {
  private readonly clusters = inject(ClustersApi);
  private readonly delivery = inject(DeliveryApi);
  private readonly router = inject(Router);
  private readonly destroyRef = inject(DestroyRef);

  readonly mode = input<'setup' | 'manage'>('manage');
  readonly cluster = input<Cluster | null>(null);
  readonly environments = input<Environment[]>([]);
  readonly startAt = input<number>(3);
  /** The Cluster's runtime agent as last seen, when re-enrolling one. */
  readonly installed = input<RuntimeAgentStatus | null>(null);
  readonly done = output<void>();

  protected readonly step = linkedSignal(() => this.startAt());

  /**
   * Re-enrolling, which opens on the install step, only swaps the token: a
   * running runtime agent reads it when it starts, so a restart is enough, and
   * its chart values stay as installed. The guide cannot know those values,
   * so writing new ones would quietly drop its namespaces, registry logins,
   * and CA. Changing them goes back through step 2 and a helm upgrade.
   */
  protected readonly keepSettings = linkedSignal(() => this.startAt() === 3);

  /** Leaves re-enrolment for a full install with new settings. */
  protected changeSettings(): void {
    this.keepSettings.set(false);
    this.enrolment.set(null);
    this.copied.set(null);
    this.goTo(2);
  }

  /** Moves to a step. Leaving step 4 stops its polling. */
  protected goTo(step: number): void {
    if (step !== 4) {
      this.stopPolling();
    }
    this.step.set(step);
  }
  protected readonly current = linkedSignal<Cluster | null>(() => this.cluster());

  // Step 1: name the cluster.
  private readonly model = signal({ ...emptyCluster });
  protected readonly clusterForm = form(this.model, (path) => {
    required(path.display_name, { message: 'Name the cluster, such as Prod EU.' });
    maxLength(path.display_name, 255, { message: 'Use at most 255 characters.' });
    required(path.slug, { message: 'Give the cluster an address.' });
    pattern(path.slug, slugPattern, {
      message: 'Use lower-case letters and digits, with single hyphens between words.',
    });
    maxLength(path.slug, 63, { message: 'Use at most 63 characters.' });
  });
  protected readonly creating = new RequestStatus();
  private slugTyped = false;

  protected nameChanged(): void {
    if (!this.slugTyped) {
      this.model.update((m) => ({ ...m, slug: slugify(m.display_name) }));
    }
  }

  protected slugChanged(): void {
    this.slugTyped = true;
  }

  protected async createCluster(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.clusterForm, async () => {
      const model = this.model();
      let created: Cluster | null = null;
      const ok = await this.creating.run(async () => {
        created = await this.clusters.createCluster({
          display_name: model.display_name.trim(),
          slug: model.slug,
        });
      });
      if (ok && created) {
        this.current.set(created);
        this.goTo(2);
      }
      return undefined;
    });
  }

  // Step 2: what the runtime agent may do. These only shape the chart values; the
  // cluster's RBAC is the control.
  protected readonly choices = signal<AgentChoices>({
    observeAll: true,
    observeNamespaces: '',
    executeNamespaces: '',
    allowRBAC: false,
    customResources: 'none',
    customResourceNames: '',
    agentNamespace: 'ivaldi-system',
    authentication: 'bearer',
    privateRegistries: false,
    registryHosts: '',
    privateCA: false,
  });
  protected readonly observeAll = computed(() => this.choices().observeAll);
  protected readonly agentNamespace = computed(() => this.choices().agentNamespace);
  protected setObserveAll(value: boolean): void {
    this.choices.update((c) => ({ ...c, observeAll: value }));
  }
  protected setObserveNamespaces(value: string): void {
    this.choices.update((c) => ({ ...c, observeNamespaces: value }));
  }
  protected setExecuteNamespaces(value: string): void {
    this.choices.update((c) => ({ ...c, executeNamespaces: value }));
  }
  protected setAllowRBAC(value: boolean): void {
    this.choices.update((c) => ({ ...c, allowRBAC: value }));
  }
  protected setCustomResources(value: CustomResourceAccess): void {
    this.choices.update((c) => ({ ...c, customResources: value }));
  }
  protected setCustomResourceNames(value: string): void {
    this.choices.update((c) => ({ ...c, customResourceNames: value }));
  }
  protected setAgentNamespace(value: string): void {
    this.choices.update((c) => ({ ...c, agentNamespace: value }));
  }
  protected setAuthentication(value: 'bearer' | 'kubernetes'): void {
    this.choices.update((c) => ({ ...c, authentication: value }));
  }
  protected setPrivateRegistries(value: boolean): void {
    this.choices.update((c) => ({ ...c, privateRegistries: value }));
  }
  protected setRegistryHosts(value: string): void {
    this.choices.update((c) => ({ ...c, registryHosts: value }));
  }
  protected setPrivateCA(value: boolean): void {
    this.choices.update((c) => ({ ...c, privateCA: value }));
  }

  protected readonly registrySecret = registrySecretName;

  /** The hosts the pull Secret holds a login for; none unless asked for. */
  protected readonly registryHosts = computed(() =>
    this.choices().privateRegistries ? registryHostList(this.choices().registryHosts) : [],
  );

  /**
   * What is wrong with the step 2 choices, if anything. Namespaces go into
   * values.yaml as they are, so anything but a Kubernetes namespace name
   * would corrupt the file.
   */
  protected readonly choicesError = computed(() => {
    const c = this.choices();
    if (!dnsLabel.test(c.agentNamespace)) {
      return 'The runtime agent namespace must be a Kubernetes namespace: lower-case letters, digits and hyphens.';
    }
    const named = [
      ...(c.observeAll ? [] : namespaceList(c.observeNamespaces)),
      ...namespaceList(c.executeNamespaces),
    ];
    const bad = named.filter((ns) => !dnsLabel.test(ns));
    if (bad.length > 0) {
      return `${bad.join(', ')} ${bad.length === 1 ? 'is not a' : 'are not'} Kubernetes namespace${bad.length === 1 ? '' : 's'}: use lower-case letters, digits and hyphens.`;
    }
    if (c.customResources === 'listed') {
      const names = customResourceList(c.customResourceNames);
      if (names.length === 0) {
        return 'Name the custom resources charts may create, such as middlewares.traefik.io.';
      }
      const badNames = invalidCustomResources(names);
      if (badNames.length > 0) {
        return `${badNames.join(', ')} ${badNames.length === 1 ? 'is not a custom resource' : 'are not custom resources'}: give each as resource.group, such as middlewares.traefik.io.`;
      }
    }
    if (c.privateRegistries) {
      const hosts = registryHostList(c.registryHosts);
      if (hosts.length === 0) {
        return 'Name the hosts that need a login, such as charts.example.com.';
      }
      const badHosts = invalidRegistryHosts(hosts);
      if (badHosts.length > 0) {
        return `${badHosts.join(', ')} ${badHosts.length === 1 ? 'is not a host' : 'are not hosts'}: give only the host and any port, such as charts.example.com or registry.example.com:5000.`;
      }
    }
    return null;
  });

  // Step 3: mint a token and show how to install the chart.
  /** The latest enrolment, token included. It is cleared on leaving step 3. */
  protected readonly enrolment = signal<IssuedEnrolment | null>(null);
  protected readonly minting = new RequestStatus();
  protected readonly copied = signal<string | null>(null);
  protected readonly copyError = signal<string | null>(null);
  /**
   * The Cluster's runtime agent when the token was minted, so step 4 waits for a new
   * one: re-enrolling a Cluster must not tick off the old runtime agent's reports.
   */
  private readonly previousAgent = signal<string | null>(null);
  /** When the token was minted and when it expires, kept after it is cleared. */
  private readonly mintedAt = signal(0);
  private readonly expiresAt = signal(0);

  protected async mint(): Promise<void> {
    const cluster = this.current();
    if (!cluster) {
      return;
    }
    await this.minting.run(async () => {
      const issued = await this.clusters.createEnrolment(cluster.id, this.choices().authentication);
      this.previousAgent.set(
        this.status()?.runtime_agent_principal_id ?? cluster.runtime_agent_principal_id ?? null,
      );
      this.mintedAt.set(Date.now());
      this.expiresAt.set(Date.parse(issued.expires_at));
      this.enrolment.set(issued);
    });
  }

  protected async install(): Promise<void> {
    this.enrolment.set(null);
    this.copied.set(null);
    this.goTo(3);
    await this.mint();
    if (!this.enrolment()) {
      this.goTo(2);
    }
  }

  protected valuesYaml(): string {
    const install = this.enrolment()?.install;
    return install ? agentValues(install.server_url, this.choices()) : '';
  }

  /** Makes the runtime agent read the new token, keeping its chart values. */
  protected restartCommand(): string {
    return `kubectl -n ${this.agentNamespace()} rollout restart deployment/ivaldi-k8s-agent`;
  }

  /** Re-enrolment's commands: the token's Secret, then a restart. */
  protected reenrolCommands(): string {
    return `${this.secretCommand()}\n${this.restartCommand()}`;
  }

  /** Mints a token for another method, when the installed one is not known. */
  protected async remint(method: 'bearer' | 'kubernetes'): Promise<void> {
    this.setAuthentication(method);
    await this.install();
  }

  protected namespaceCommand(): string {
    return `kubectl create namespace ${this.agentNamespace()} --dry-run=client -o yaml | kubectl apply -f -`;
  }

  /**
   * Puts the token in a Secret without writing it into the shell's history:
   * `read -s` takes it from a prompt, and the variable is unset afterwards.
   */
  protected secretCommand(): string {
    return [
      'read -rs IVALDI_ENROLMENT_TOKEN  # paste the token, then press Enter',
      `kubectl -n ${this.agentNamespace()} create secret generic ${enrolmentSecretName} --from-literal=token="$IVALDI_ENROLMENT_TOKEN" --dry-run=client -o yaml | kubectl apply -f -`,
      'unset IVALDI_ENROLMENT_TOKEN',
    ].join('\n');
  }

  /** The commands for the registry login and CA, each only when asked for. */
  protected registryCommands(): string {
    const hosts = this.registryHosts();
    return [
      ...(hosts.length > 0 ? [registrySecretCommand(this.agentNamespace(), hosts)] : []),
      ...(this.choices().privateCA ? [registryCACommand(this.agentNamespace())] : []),
    ].join('\n');
  }

  /** Every command step 3 shows, in the order to run them. */
  protected installCommands(): string {
    return [
      this.namespaceCommand(),
      this.secretCommand(),
      this.registryCommands(),
      this.helmCommand(),
    ]
      .filter(Boolean)
      .join('\n');
  }

  /** Leaves out --version when this control plane is not a release build. */
  protected helmCommand(): string {
    const install = this.enrolment()?.install;
    const version = install?.chart_version ? ` --version ${install.chart_version}` : '';
    return `helm upgrade --install ivaldi-k8s-agent ${install?.chart ?? '<chart>'}${version} --namespace ${this.agentNamespace()} --create-namespace -f values.yaml`;
  }

  protected async copy(text: string, key: string): Promise<void> {
    this.copyError.set(null);
    try {
      if (!navigator.clipboard) {
        throw new Error('no clipboard');
      }
      await navigator.clipboard.writeText(text);
      this.copied.set(key);
    } catch {
      this.copied.set(null);
      this.copyError.set('Copying was blocked. Select the text and copy it yourself.');
    }
  }

  // Step 4: wait for the runtime agent.
  protected readonly status = signal<RuntimeAgentStatus | null>(null);
  private timer: ReturnType<typeof setInterval> | undefined;
  /** The clock step 4 reads, advanced by each poll. */
  private readonly now = signal(Date.now());
  /** When step 4 last saw a check pass, for noticing a stall. */
  private readonly progressAt = signal(0);
  private passing = 0;

  protected startWaiting(): void {
    // The token is shown only on step 3: leaving it forgets the token.
    this.enrolment.set(null);
    this.copied.set(null);
    this.goTo(4);
    this.passing = 0;
    this.now.set(Date.now());
    this.progressAt.set(Date.now());
    this.stopPolling();
    void this.refresh();
    this.timer = setInterval(() => void this.refresh(), pollMs);
  }

  private async refresh(): Promise<void> {
    const cluster = this.current();
    if (!cluster) {
      return;
    }
    try {
      this.status.set(await this.clusters.agentStatus(cluster.id));
    } catch {
      // A failed poll is transient; the next one tries again.
    }
    this.now.set(Date.now());
    const passing = this.checks().filter((check) => check.ok).length;
    if (passing !== this.passing) {
      this.passing = passing;
      this.progressAt.set(this.now());
    }
    if (passing === this.checks().length) {
      this.stopPolling();
    }
  }

  private stopPolling(): void {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = undefined;
    }
  }

  /**
   * The status of the runtime agent enrolled with this guide's token, or null while
   * the Cluster still has the runtime agent it had before: re-enrolment waits for a
   * new principal, which every redeem creates.
   */
  private readonly fresh = computed(() => {
    const s = this.status();
    return s?.runtime_agent_principal_id && s.runtime_agent_principal_id !== this.previousAgent()
      ? s
      : null;
  });

  protected readonly checks = computed(() => {
    const s = this.fresh();
    return [
      { label: 'Enrolment token redeemed', ok: !!s?.redeemed_at },
      { label: 'First heartbeat received', ok: !!s?.last_seen_at },
      {
        label: s?.kubernetes_version
          ? `Kubernetes version reported: ${s.kubernetes_version}`
          : 'Kubernetes version reported',
        ok: !!s?.kubernetes_version,
      },
      {
        label: s?.runtime_agent_version
          ? `Runtime agent version reported: ${s.runtime_agent_version}`
          : 'Runtime agent version reported',
        ok: !!s?.runtime_agent_version,
      },
    ];
  });

  protected readonly connected = computed(() => !!this.fresh()?.last_seen_at);

  /** A refused redeem since this guide's token was minted. */
  protected readonly refusal = computed(() => {
    const failure = this.status()?.last_failure;
    return failure && Date.parse(failure.at) >= this.mintedAt() - 1000 ? failure : null;
  });

  /** The token expired before a runtime agent redeemed it. */
  protected readonly tokenExpired = computed(
    () => !this.fresh()?.redeemed_at && this.expiresAt() > 0 && this.now() > this.expiresAt(),
  );

  /**
   * What to check when the guide has seen no progress for two minutes, keyed
   * to the first step that has not happened.
   */
  protected readonly troubleshooting = computed<string[]>(() => {
    if (this.connected() || this.tokenExpired() || this.now() - this.progressAt() < stallMs) {
      return [];
    }
    const ns = this.agentNamespace();
    if (!this.fresh()?.redeemed_at) {
      const tips = [
        `Is the runtime agent's pod running? kubectl -n ${ns} get pods,events`,
        'Can the cluster reach the control plane? Check egress rules, any proxy, and that the cluster trusts its TLS certificate.',
        'Was the token already used, or is the Secret missing? Mint a new token and create the Secret again.',
      ];
      if (this.keepSettings()) {
        tips.push(
          `Did the runtime agent restart after the Secret changed? It reads the token only when it starts: kubectl -n ${ns} rollout status deployment/ivaldi-k8s-agent`,
          'Is the token for the method the runtime agent was installed with? Its values.yaml says so under agent.authentication.',
        );
      }
      if (this.choices().authentication === 'kubernetes') {
        tips.push(
          "Does this control plane trust the cluster's OIDC issuer? It must be listed in runners.kubernetes_issuers.",
        );
      }
      return tips;
    }
    return [
      `The runtime agent enrolled but has not reported. Check its logs: kubectl -n ${ns} logs deploy/ivaldi-k8s-agent`,
      'Can the cluster still reach the control plane? Check egress rules and any proxy.',
    ];
  });

  // Step 5: add Targets.
  private readonly targetModel = signal({ environment_id: '', display_name: '', namespace: '' });
  protected readonly targetForm = form(this.targetModel, (path) => {
    required(path.environment_id, { message: 'Choose an Environment.' });
    required(path.display_name, { message: 'Name the Target.' });
    required(path.namespace, { message: 'Give the namespace.' });
    pattern(path.namespace, dnsLabel, {
      message: 'Use a Kubernetes namespace: lower-case letters, digits and hyphens.',
    });
  });
  protected readonly addingTarget = new RequestStatus();
  protected readonly addedTarget = signal('');

  /**
   * Opening on the install step, as re-enrolling does, mints its token, for
   * the method the runtime agent last authenticated with when that is known.
   */
  ngOnInit(): void {
    if (this.step() === 3 && !this.enrolment()) {
      const method = installedMethod(this.installed());
      if (method) {
        this.setAuthentication(method);
      }
      void this.install();
    }
  }

  /** The installed runtime agent's method is known, so it is not offered. */
  protected readonly methodKnown = computed(() => !!installedMethod(this.installed()));

  constructor() {
    this.destroyRef.onDestroy(() => this.stopPolling());
    effect(() => {
      const environments = this.environments();
      if (environments.length > 0 && !this.targetModel().environment_id) {
        this.targetModel.update((m) => ({ ...m, environment_id: environments[0].id }));
      }
    });
  }

  protected async addTarget(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.targetForm, async () => {
      const cluster = this.current();
      const model = this.targetModel();
      if (!cluster) {
        return undefined;
      }
      await this.addingTarget.run(async () => {
        const target = await this.delivery.createTarget(model.environment_id, {
          display_name: model.display_name.trim(),
          cluster: cluster.slug,
          namespace: model.namespace.trim(),
        });
        this.addedTarget.set(target.display_name);
      });
      return undefined;
    });
  }

  protected finish(): void {
    this.stopPolling();
    if (this.mode() === 'setup') {
      void this.router.navigate(['/setup/done']);
      return;
    }
    this.done.emit();
  }

  protected errorOf(error: unknown): string | null {
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  }

  protected readonly mintError = computed(() => this.errorOf(this.minting.error()));
  protected readonly createError = computed(() => this.errorOf(this.creating.error()));
  protected readonly targetError = computed(() => this.errorOf(this.addingTarget.error()));
}

/** The enrolment method a runtime agent's live credential came from, if known. */
function installedMethod(status: RuntimeAgentStatus | null): 'bearer' | 'kubernetes' | null {
  switch (status?.credential_kind) {
    case 'bearer_token':
      return 'bearer';
    case 'kubernetes_service_account':
      return 'kubernetes';
    default:
      return null;
  }
}
