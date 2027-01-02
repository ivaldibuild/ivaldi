/**
 * The control plane's types under the names the web app uses. They come from
 * `schema.gen.ts`, which is generated from the API's description
 * (`api/openapi.json`), so they cannot drift from what the control plane sends.
 * Regenerate both with `make openapi` from the repository root.
 */
import type { components } from './schema.gen';

type Schemas = components['schemas'];

export type Workspace = Schemas['WorkspaceSnapshot'];
export type Project = Schemas['ProjectSnapshot'];

/** A setting's value as stored at one level. */
export type Setting = Schemas['SettingSnapshot'];
/** A setting's effective value at a level, and where it comes from. */
export type ResolvedSetting = Schemas['Resolved'];
/** Where a setting's value is stored. */
export type SettingLevel = NonNullable<ResolvedSetting['level']>;

export type TeamMember = Schemas['TeamMemberSnapshot'];
export type TeamRole = TeamMember['role'];
export type Team = Schemas['TeamSnapshot'];
export type Agent = Schemas['AgentSnapshot'];
/** An Agent as a list shows it, with its Teams but not the full prompt. */
export type AgentSummary = Schemas['AgentSummary'];
/** One Agent with its system prompt and Teams. */
export type AgentDetail = Schemas['AgentDetail'];
export type DefaultProject = Schemas['DefaultProject'];
export type UpdateAgent = Omit<Schemas['UpdateAgentRequestBody'], '$schema'>;

export type Cluster = Schemas['ClusterSnapshot'];
/** A Cluster's enrolled runtime agent and credential state, from `GET /v1/clusters/{id}/runtime-agent`. */
export type RuntimeAgentStatus = Schemas['RuntimeAgentStatus'];
/** A new enrolment token and how to install the runtime agent that redeems it. */
export type IssuedEnrolment = Schemas['IssuedEnrolment'];
export type InstallDetails = Schemas['InstallDetails'];

export type Environment = Schemas['EnvironmentSnapshot'];
export type Tier = Environment['tier'];
export type Target = Schemas['TargetSnapshot'];
export type LifecyclePhase = Schemas['LifecyclePhaseSnapshot'];
export type Lifecycle = Schemas['LifecycleSnapshot'];

export type Application = Schemas['ApplicationSnapshot'];
/** Where a Workspace's Applications run, from `GET /v1/workspaces/{id}/runs-on`. */
export type WorkspaceRunsOn = Schemas['WorkspaceRunsOn'];
export type RunsOnApplication = Schemas['RunsOnApplication'];
export type RunsOnProject = Schemas['RunsOnProject'];
export type RunsOnTeam = Schemas['RunsOnTeam'];
export type RunsOnTarget = Schemas['RunsOnTarget'];
export type Artifact = Schemas['ArtifactSnapshot'];
export type ArtifactKind = Artifact['artifact_kind'];
export type ChannelRule = Schemas['ChannelRuleSnapshot'];
export type Channel = Schemas['ChannelSnapshot'];
export type ChannelRuleKind = ChannelRule['kind'];
/** A Channel rule as the control plane takes it, without the JSON Schema link. */
export type ChannelRuleBody = Omit<Schemas['RuleBody'], '$schema'>;
export type Placement = Schemas['PlacementSnapshot'];

/** Where a Workspace's artifacts are stored: an OCI registry or a classic Helm chart repository. */
export type Registry = Schemas['RegistrySnapshot'];
export type RegistryKind = Registry['kind'];

/** A rule that makes Deployments to some Environments wait for a person's approval. */
export type ApprovalRule = Schemas['ApprovalRuleSnapshot'];
export type ApprovalRuleLevel = ApprovalRule['level'];

/** A secret manager a runtime agent reads secret variables from; it holds no credential. */
export type SecretStore = Schemas['SecretStoreSnapshot'];
/** The issuer federated Secret Stores trust, or null when the installation has no federation keys. */
export type Federation = Schemas['Federation'];
/** A Worker Pool whose workers read keys from a Secret Store. */
export type WorkerPoolRef = Schemas['WorkerPoolRef'];
export type SecretStoreKind = SecretStore['kind'];
export type SecretStoreMode = SecretStore['access']['mode'];
export type SecretStoreMethod = NonNullable<SecretStore['access']['method']>;
/** What a runtime agent serving a Workspace's Environments last reported it can open Secret Stores with. */
export type RuntimeAgentSecrets = Schemas['RuntimeAgentSecrets'];
export type RuntimeAgentChartSources = Schemas['RuntimeAgentChartSources'];
export type MintingCredential = Schemas['MintingCredentialBody'];
/** Where a secret variable's value is kept: never the secret itself. */
export type SecretReference = Schemas['SecretReference'];

/** A named piece of configuration a Project's Applications, or one Application, deploy with. */
/**
 * The generated types can't say an object is null, so these say it: a text variable's value has
 * no `secret`.
 */
export type VariableValue = Omit<Schemas['VariableValueSnapshot'], 'secret'> & {
  secret: SecretReference | null;
};
export type Variable = Omit<Schemas['VariableSnapshot'], 'values'> & { values: VariableValue[] };
/** The Deployments a value applies to; an empty list matches any. */
export type VariableScope = Schemas['VariableScope'];

/** A value that matches a Deployment: a text variable's text, or where a secret is kept. */
export type ResolvedValue = Omit<Schemas['ResolvedValue'], 'secret'> & {
  secret: SecretReference | null;
};
/**
 * A variable as one Deployment gets it: the value that wins and the ones it beat. `winner` is null
 * when no value applies.
 */
export type ResolvedVariable = Omit<Schemas['ResolvedVariable'], 'winner' | 'beaten'> & {
  winner: ResolvedValue | null;
  beaten: ResolvedValue[];
};
/**
 * A variable a Deployment would get differently from what the Target runs with: `before` is what
 * it runs with and `after` what it would get, null when there is none.
 */
export interface VariableChange {
  name: string;
  before: ResolvedVariable | null;
  after: ResolvedVariable | null;
}
/**
 * How a Deployment's variables differ from what the Target runs with. `against` says what they are
 * compared with; when it is not a Deployment, every variable is listed as new.
 */
export type VariableChanges = Omit<Schemas['VariableChanges'], 'changes'> & {
  changes: VariableChange[];
};
/**
 * A Release's current revision of variables, and what a Target would get of them. `revision` is
 * null for a Release created before variables were snapshotted.
 */
export interface ReleaseVariables {
  revision: Schemas['ReleaseVariablesSnapshot'] | null;
  resolved: ResolvedVariable[];
}

/**
 * What refreshing a Release's variables changes, or would change. `revision` is the Release's
 * current revision after the call, null when it has none.
 */
export type ReleaseVariablesRefresh = Omit<Schemas['ReleaseVariablesRefresh'], 'revision'> & {
  revision: Schemas['ReleaseVariablesSnapshot'] | null;
};

/** A Release with each of its Builds in full, from `GET /v1/releases/{id}`. */
export type Release = Schemas['Release'];
export type ReleaseStatus = Release['status'];
export type ReleaseBuild = Schemas['ReleaseBuild'];
export type Build = Schemas['BuildSnapshot'];

/**
 * How Releases are applied on a Target, as a change states it: the artifact holding the
 * definition, values files, and the Helm release, which may be left out to keep the one in use.
 */
export type ApplyConfig = Schemas['ApplyConfigBody'];
export type Deployment = Schemas['DeploymentSnapshot'];
export type DeploymentStatus = Deployment['status'];
/** A rule an observed Deployment broke: another tool deployed what Ivaldi would have refused. */
export type DeploymentFinding = Deployment['findings'][number];
export type DeploymentEvent = Schemas['DeploymentEventSnapshot'];
/** A Deployment with its timeline, from `GET /v1/deployments/{id}`. */
export type DeploymentDetail = Schemas['DeploymentDetail'];
/** A page of the log the runtime agent kept while applying a Deployment. */
export type DeploymentLog = Schemas['DeploymentLog'];
export type DeploymentLogLine = Schemas['DeploymentLogLine'];
/** What a Release would change on a Target, and the checks before it can deploy there. */
export type ReleaseChanges = Omit<Schemas['ReleaseChanges'], 'variable_changes'> & {
  variable_changes: VariableChanges;
};
/** Where a Release is in its Lifecycle, and where it can be promoted to. */
export type ReleaseProgress = Schemas['ReleaseProgress'];
export type PhaseProgress = Schemas['PhaseProgress'];
export type EnvironmentProgress = Schemas['EnvironmentProgress'];
/** What went wrong with a Release somewhere it had been healthy. */
export type ReleaseProblem = NonNullable<Schemas['TargetProgress']['problem']>;
/** Whether a Deployment requested now would wait for approval, and why. */
export type DeploymentApproval = Schemas['DeploymentApproval'];
export type DeploymentCheck = Schemas['DeploymentCheck'];

/** The caller's Organisation as `GET /v1/organization` returns it. */
export type Organization = Schemas['Organization'];

export type MeRole = Schemas['MeRole'];
/** The signed-in caller, from `GET /v1/me`. */
export type Me = Schemas['Me'];

/** An account at a provider, such as GitHub, that the caller connected to say it is theirs. */
export type LinkedAccount = Schemas['LinkedAccountSnapshot'];
/** Where to send someone to connect their account, from `POST /v1/me/linked-accounts/authorizations`. */
export type LinkedAccountStart = Schemas['LinkedAccountStart'];
/** What the provider sent back, for `POST /v1/me/linked-accounts`. */
export type ConnectLinkedAccount = Omit<Schemas['ConnectLinkedAccountRequestBody'], '$schema'>;

/** One of the Organisation's users, from `GET /v1/people`. */
export type Person = Schemas['Person'];
/** A role granted on a resource, from `GET /v1/grants`. */
export type Grant = Schemas['Grant'];
export type BuiltInRole = Schemas['CreateGrantRequestBody']['role'];

/** A non-person principal, such as CI, from `GET /v1/service-accounts`. */
export type ServiceAccount = Schemas['ServiceAccount'];
/** A service account's API token, without its secret. */
export type ApiToken = Schemas['APITokenSnapshot'];
/** A token as it is issued: the only time its secret is shown. */
export type IssuedApiToken = Schemas['IssuedToken'];

/** How the Organisation reaches one version-control account, such as a GitHub App installation. */
export type Connection = Schemas['ConnectionSnapshot'];
export type ConnectionProvider = Connection['provider'];
/** Where to send someone to install a provider's app, or to authorize it where it is already installed, from `POST /v1/connections/installations`. */
export type InstallationStart = Schemas['InstallationStartSnapshot'];
/** What the provider sent back after an install, for `POST /v1/connections/installations/complete`. */
export type CompleteInstallation = Omit<Schemas['CompleteInstallationRequestBody'], '$schema'>;
/** What the provider sent back after someone authorized an app that is already installed. */
export type ListInstallations = Omit<Schemas['ListInstallationsRequestBody'], '$schema'>;
/** The app's installations someone can access, and the proof that lets them connect one. */
export type InstallationChoices = Schemas['InstallationChoicesSnapshot'];
/** An installation chosen from `InstallationChoices`, with its proof. */
export type ConnectInstallation = Omit<Schemas['ConnectInstallationRequestBody'], '$schema'>;
/** A repository a Connection's account lets Ivaldi read, which can become a Source. */
export type Repository = Schemas['RepositorySnapshot'];
/** A repository connected to a Project through a Connection. */
export type Source = Schemas['SourceSnapshot'];
/** A provider whose accounts are connected by installing its app. */
export type InstallableProvider = CompleteInstallation['provider'];

/** Which of the asked permissions the signed-in person holds on a resource. */
export type MyPermissions = Schemas['MyPermissions'];

/** A cursor-paged list's page, with its cursors. */
export interface CursorPage<T> {
  items: T[];
  total_count: number;
  has_next: boolean;
  next_cursor: string | null;
}

/** One message to the signed-in person, from `GET /v1/notifications`. */
export type Notification = Schemas['NotificationSnapshot'];

/** A request for a person's approval, with whether the caller could decide it. */
export type ApprovalRequest = Schemas['ApprovalRequestView'];
export type ApprovalState = ApprovalRequest['state'];
/** What a Deployment's approval request shows its approvers. */
/**
 * What an approval request for a Deployment shows. A request opened before variable changes were
 * recorded has no `variable_changes`.
 */
export type DeploymentApprovalSummary = Omit<
  Schemas['DeploymentApprovalSummary'],
  'variable_changes'
> & {
  variable_changes?: VariableChanges;
};

/** Any of the Organisation's principals by name, from `GET /v1/principals`. */
export type NamedPrincipal = Schemas['NamedPrincipal'];
