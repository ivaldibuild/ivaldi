import { Artifact, Channel, ChannelRule, ChannelRuleBody, ChannelRuleKind } from '../../api/models';

/**
 * A Channel rule as the rule form edits it. The control plane keeps a version rule as a range
 * (with an optional pre-release pattern) or a pattern, and a git_ref rule as a list of globs;
 * `ruleFields` and `ruleBody` convert between the two.
 */
export interface RuleFields {
  kind: ChannelRuleKind;
  /** The artifact whose Build the rule checks, or '' for the Release (version) or every Build (git_ref). */
  artifact_id: string;
  version_match: 'range' | 'pattern';
  range: string;
  /** Which pre-release tags a range admits: any, none (stable versions only), or a pattern's. */
  pre_release: 'any' | 'none' | 'custom';
  pre_release_pattern: string;
  pattern: string;
  /** Git ref globs, one per line. */
  refs: string;
}

interface RuleConfig {
  range?: string;
  pre_release?: string;
  pattern?: string;
  patterns?: string[];
}

/** The pre-release pattern that admits only versions without a pre-release tag. */
const stableOnly = '^$';

/** As many patterns as the control plane takes in one git_ref rule. */
export const maxRefPatterns = 50;

export const ruleKinds: { value: ChannelRuleKind; label: string; description: string }[] = [
  {
    value: 'version',
    label: 'Version',
    description: 'The Release’s version, or one artifact’s Build version, is in a range.',
  },
  {
    value: 'git_ref',
    label: 'Git ref',
    description: 'Builds were built from a branch or tag, such as refs/heads/main.',
  },
];

/** The form's fields for a rule, or for a new one. */
export function ruleFields(rule?: ChannelRule | ChannelRuleBody | null): RuleFields {
  const fields: RuleFields = {
    kind: rule?.kind ?? 'version',
    artifact_id: rule?.artifact_id ?? '',
    version_match: 'range',
    range: '',
    pre_release: 'any',
    pre_release_pattern: '',
    pattern: '',
    refs: '',
  };
  const config = (rule?.config ?? {}) as RuleConfig;
  if (fields.kind === 'version') {
    if (config.pattern) {
      fields.version_match = 'pattern';
      fields.pattern = config.pattern;
    } else {
      fields.range = config.range ?? '';
      if (config.pre_release === stableOnly) {
        fields.pre_release = 'none';
      } else if (config.pre_release !== undefined) {
        fields.pre_release = 'custom';
        fields.pre_release_pattern = config.pre_release;
      }
    }
  } else {
    fields.refs = (config.patterns ?? []).join('\n');
  }
  return fields;
}

/** The rule as the control plane takes it. */
export function ruleBody(fields: RuleFields): ChannelRuleBody {
  let config: RuleConfig;
  if (fields.kind === 'git_ref') {
    config = { patterns: refLines(fields.refs) };
  } else if (fields.version_match === 'pattern') {
    config = { pattern: fields.pattern.trim() };
  } else {
    config = { range: fields.range.trim() };
    if (fields.pre_release === 'none') {
      config.pre_release = stableOnly;
    } else if (fields.pre_release === 'custom') {
      config.pre_release = fields.pre_release_pattern.trim();
    }
  }
  return {
    kind: fields.kind,
    ...(fields.artifact_id ? { artifact_id: fields.artifact_id } : {}),
    config,
  };
}

export function refLines(text: string): string[] {
  return text
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean);
}

// Versions, as pkg/release parses them.

interface Version {
  parts: number[];
  preRelease: string;
}

const number = /^(0|[1-9]\d*)$/;

function identifiersValid(s: string, preRelease: boolean): boolean {
  return (
    s !== '' &&
    s
      .split('.')
      .every(
        (id) => /^[0-9A-Za-z-]+$/.test(id) && !(preRelease && /^\d+$/.test(id) && /^0\d/.test(id)),
      )
  );
}

/** Parses a version such as 1.4.0-beta.2, or says why it isn't one. */
function parseVersion(s: string): Version | string {
  let rest = s.startsWith('v') ? s.slice(1) : s;
  const plus = rest.indexOf('+');
  if (plus >= 0) {
    if (!identifiersValid(rest.slice(plus + 1), false)) {
      return `${s} has invalid build metadata.`;
    }
    rest = rest.slice(0, plus);
  }
  let preRelease = '';
  const dash = rest.indexOf('-');
  if (dash >= 0) {
    preRelease = rest.slice(dash + 1);
    rest = rest.slice(0, dash);
    if (!identifiersValid(preRelease, true)) {
      return `${s} has an invalid pre-release tag.`;
    }
  }
  const parts = rest.split('.');
  if (parts.length > 4) {
    return `${s} has more than 4 numbers.`;
  }
  if (!parts.every((p) => number.test(p))) {
    return `${s} isn't a version: give numbers separated by dots, such as 2.0 or 1.4.0.`;
  }
  return { parts: parts.map(Number), preRelease };
}

function compareVersions(a: Version, b: Version): number {
  for (let i = 0; i < Math.max(a.parts.length, b.parts.length); i++) {
    const x = a.parts[i] ?? 0;
    const y = b.parts[i] ?? 0;
    if (x !== y) {
      return x < y ? -1 : 1;
    }
  }
  if (a.preRelease === b.preRelease) {
    return 0;
  }
  if (a.preRelease === '') {
    return 1;
  }
  if (b.preRelease === '') {
    return -1;
  }
  const as = a.preRelease.split('.');
  const bs = b.preRelease.split('.');
  for (let i = 0; i < Math.min(as.length, bs.length); i++) {
    const [x, y] = [as[i], bs[i]];
    const [xn, yn] = [/^\d+$/.test(x), /^\d+$/.test(y)];
    if (xn && yn && Number(x) !== Number(y)) {
      return Number(x) < Number(y) ? -1 : 1;
    }
    if (xn !== yn) {
      return xn ? -1 : 1;
    }
    if (!xn && x !== y) {
      return x < y ? -1 : 1;
    }
  }
  return Math.sign(as.length - bs.length);
}

interface Range {
  min: Version | null;
  max: Version | null;
  minText: string;
  maxText: string;
  minInclusive: boolean;
  maxInclusive: boolean;
}

/** Parses a range in interval notation, such as [2.0,3.0), or says why it isn't one. */
function parseRange(input: string): Range | string {
  const s = input.trim();
  if (s === '') {
    return 'Give a version range, such as [2.0,3.0).';
  }
  if (s[0] !== '[' && s[0] !== '(') {
    const v = parseVersion(s);
    return typeof v === 'string'
      ? v
      : { min: v, max: null, minText: s, maxText: '', minInclusive: true, maxInclusive: false };
  }
  const last = s[s.length - 1];
  if (s.length < 3 || (last !== ']' && last !== ')')) {
    return 'A range starts with [ or ( and ends with ] or ).';
  }
  const range: Range = {
    min: null,
    max: null,
    minText: '',
    maxText: '',
    minInclusive: s[0] === '[',
    maxInclusive: last === ']',
  };
  const inner = s.slice(1, -1);
  const comma = inner.indexOf(',');
  if (comma < 0) {
    if (!range.minInclusive || !range.maxInclusive) {
      return `A range with one version is written [${inner.trim()}].`;
    }
    const v = parseVersion(inner.trim());
    if (typeof v === 'string') {
      return v;
    }
    return { ...range, min: v, max: v, minText: inner.trim(), maxText: inner.trim() };
  }
  const lower = inner.slice(0, comma).trim();
  const upper = inner.slice(comma + 1).trim();
  if (upper.includes(',')) {
    return 'A range has one comma, between its lower and upper bounds.';
  }
  if (lower === '' && upper === '') {
    return 'A range needs a lower bound, an upper bound, or both.';
  }
  for (const [text, side] of [
    [lower, 'min'],
    [upper, 'max'],
  ] as const) {
    if (text !== '') {
      const v = parseVersion(text);
      if (typeof v === 'string') {
        return v;
      }
      range[side] = v;
      range[side === 'min' ? 'minText' : 'maxText'] = text;
    }
  }
  if (range.min && range.max) {
    const c = compareVersions(range.min, range.max);
    if (c > 0 || (c === 0 && !(range.minInclusive && range.maxInclusive))) {
      return `${s} contains no versions.`;
    }
  }
  return range;
}

export function rangeProblem(range: string): string | null {
  const parsed = parseRange(range);
  return typeof parsed === 'string' ? parsed : null;
}

/** A range in words, such as "2.0 or higher and below 3.0", or null when it doesn't parse. */
export function describeRange(range: string): string | null {
  const r = parseRange(range);
  if (typeof r === 'string') {
    return null;
  }
  if (r.min && r.max && r.minText === r.maxText) {
    return `exactly ${r.minText}`;
  }
  const bounds: string[] = [];
  if (r.min) {
    bounds.push(r.minInclusive ? `${r.minText} or higher` : `above ${r.minText}`);
  }
  if (r.max) {
    bounds.push(r.maxInclusive ? `${r.maxText} or lower` : `below ${r.maxText}`);
  }
  return bounds.join(' and ');
}

/**
 * Why a regular expression won't be accepted, or null. The control plane uses Go's RE2, which
 * has no lookarounds or backreferences; anything else JavaScript refuses, it refuses too.
 */
export function regexProblem(pattern: string): string | null {
  if (pattern.trim() === '') {
    return 'Give a regular expression.';
  }
  if (/\(\?<?[=!]|\\[1-9]/.test(pattern)) {
    return 'Lookarounds and backreferences aren’t supported.';
  }
  try {
    new RegExp(pattern);
    return null;
  } catch {
    return 'This isn’t a valid regular expression.';
  }
}

export function refsProblem(text: string): string | null {
  const refs = refLines(text);
  if (refs.length === 0) {
    return 'Give at least one Git ref, such as refs/heads/main.';
  }
  if (refs.length > maxRefPatterns) {
    return `A rule takes at most ${maxRefPatterns} refs.`;
  }
  for (const ref of refs) {
    if (/\s/.test(ref)) {
      return `${ref} has a space in it.`;
    }
    if (!ref.startsWith('refs/')) {
      return `Write ${ref} as a full ref, such as refs/heads/${ref} for a branch or refs/tags/${ref} for a tag.`;
    }
  }
  return null;
}

/** Whether a Git ref matches a glob, as the control plane matches them. */
export function matchRef(pattern: string, ref: string): boolean {
  let source = '^';
  for (let i = 0; i < pattern.length; i++) {
    const c = pattern[i];
    if (c === '*') {
      if (pattern[i + 1] === '*') {
        source += '.*';
        i++;
      } else {
        source += '[^/]*';
      }
    } else if (c === '?') {
      source += '[^/]';
    } else if (c === '[') {
      const end = pattern.indexOf(']', i + 1);
      if (end < 0) {
        source += '\\[';
        continue;
      }
      source += '[' + pattern.slice(i + 1, end).replaceAll('\\', '\\\\') + ']';
      i = end;
    } else {
      source += c.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&');
    }
  }
  try {
    return new RegExp(source + '$').test(ref);
  } catch {
    return false;
  }
}

/**
 * Whether a sample version or ref meets the rule as filled in, in words, or null when the rule or
 * the sample can't be checked yet.
 */
export function tryRule(
  fields: RuleFields,
  sample: string,
): { meets: boolean; why: string } | null {
  const value = sample.trim();
  if (value === '') {
    return null;
  }
  if (fields.kind === 'git_ref') {
    if (refsProblem(fields.refs)) {
      return null;
    }
    const meets = refLines(fields.refs).some((p) => matchRef(p, value));
    return { meets, why: meets ? `${value} matches.` : `${value} matches none of the refs.` };
  }
  if (fields.version_match === 'pattern') {
    if (regexProblem(fields.pattern)) {
      return null;
    }
    const meets = new RegExp(fields.pattern).test(value);
    return {
      meets,
      why: meets ? `${value} matches.` : `${value} doesn’t match ${fields.pattern}.`,
    };
  }
  const range = parseRange(fields.range);
  if (typeof range === 'string') {
    return null;
  }
  const version = parseVersion(value);
  if (typeof version === 'string') {
    return { meets: false, why: `${version} A range compares versions only.` };
  }
  const below = range.min ? compareVersions(version, range.min) : 1;
  const above = range.max ? compareVersions(version, range.max) : -1;
  if (below < 0 || (below === 0 && !range.minInclusive)) {
    return { meets: false, why: `${value} is below the range.` };
  }
  if (above > 0 || (above === 0 && !range.maxInclusive)) {
    return { meets: false, why: `${value} is above the range.` };
  }
  if (fields.pre_release === 'none' && version.preRelease !== '') {
    return { meets: false, why: `${value} has a pre-release tag, and only stable versions join.` };
  }
  if (fields.pre_release === 'custom') {
    if (regexProblem(fields.pre_release_pattern)) {
      return null;
    }
    if (!new RegExp(fields.pre_release_pattern).test(version.preRelease)) {
      return {
        meets: false,
        why: version.preRelease
          ? `Its pre-release tag ${version.preRelease} doesn’t match ${fields.pre_release_pattern}.`
          : `It has no pre-release tag matching ${fields.pre_release_pattern}.`,
      };
    }
  }
  return { meets: true, why: `${value} is in the range.` };
}

/** What a rule asks of a Release, in a sentence. */
export function describeRule(rule: ChannelRule | ChannelRuleBody, artifacts: Artifact[]): string {
  const name = rule.artifact_id
    ? (artifacts.find((a) => a.id === rule.artifact_id)?.name ?? null)
    : undefined;
  const config = (rule.config ?? {}) as RuleConfig;
  if (rule.kind === 'git_ref') {
    const refs = orList(config.patterns ?? []);
    if (name === undefined) {
      return `Every Build is built from ${refs}`;
    }
    return `${name ? `The ${name} Build` : 'A removed artifact’s Build'} is built from ${refs}`;
  }
  const subject =
    name === undefined
      ? 'The version'
      : name
        ? `The ${name} Build’s version`
        : 'The version of a removed artifact’s Build';
  if (config.pattern) {
    return `${subject} matches ${config.pattern}`;
  }
  let sentence = `${subject} is ${describeRange(config.range ?? '') ?? `in ${config.range}`}`;
  if (config.pre_release === stableOnly) {
    sentence += ', without a pre-release tag';
  } else if (config.pre_release !== undefined) {
    sentence += `, with a pre-release tag matching ${config.pre_release}`;
  }
  return sentence;
}

function orList(items: string[]): string {
  if (items.length <= 1) {
    return items[0] ?? '';
  }
  return `${items.slice(0, -1).join(', ')} or ${items[items.length - 1]}`;
}

/**
 * Whether a Release created without naming a Channel can meet several active Channels' rules,
 * which the control plane refuses: a Channel without rules admits every Release. `every` says no
 * Release can go without naming its Channel, as when two Channels have no rules; `some` that only
 * one that also meets another Channel's rules must.
 */
export interface ChannelOverlap {
  reach: 'every' | 'some';
  /** The active Channels without rules. */
  open: Channel[];
  message: string;
}

/** The overlap among an Application's Channels, or null when every Release can find its own. */
export function channelOverlap(channels: Channel[]): ChannelOverlap | null {
  const active = channels.filter((c) => !c.archived_at);
  const open = active.filter((c) => c.rules.length === 0);
  if (active.length < 2 || open.length === 0) {
    return null;
  }
  if (open.length > 1) {
    const names = open.map((c) => c.display_name);
    const list = `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`;
    return {
      reach: 'every',
      open,
      message: `${list} have no rules, so every Release meets ${open.length === 2 ? 'both' : 'all of them'}. Each Release must name its Channel when it is created.`,
    };
  }
  return {
    reach: 'some',
    open,
    message: `${open[0].display_name} has no rules, so it admits every Release. A Release that also meets another Channel's rules must name its Channel when it is created.`,
  };
}
