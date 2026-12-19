import { Artifact, ChannelRuleBody } from '../../api/models';
import {
  describeRange,
  describeRule,
  matchRef,
  rangeProblem,
  refsProblem,
  regexProblem,
  ruleBody,
  ruleFields,
  tryRule,
} from './channel-rules';

describe('channel rules', () => {
  it('turns stored rules into form fields and back without changing them', () => {
    const rules: ChannelRuleBody[] = [
      { kind: 'version', config: { range: '[2.0,3.0)', pre_release: '^$' } },
      { kind: 'version', config: { range: '2.0', pre_release: '^rc' } },
      { kind: 'version', config: { range: '(,3.0]' } },
      { kind: 'version', artifact_id: 'art_api', config: { pattern: '^build-\\d+$' } },
      { kind: 'git_ref', config: { patterns: ['refs/heads/main', 'refs/heads/hotfix/**'] } },
    ];
    for (const rule of rules) {
      expect(ruleBody(ruleFields(rule))).toEqual(rule);
    }
    expect(ruleFields(rules[0]).pre_release).toBe('none');
    expect(ruleFields(rules[1]).pre_release).toBe('custom');
  });

  it('checks version ranges as the control plane parses them', () => {
    for (const valid of [
      '2.0',
      'v2.0.1',
      '[2.0]',
      '[2.0,3.0)',
      '(2.0,)',
      '(,3.0]',
      '[1.0-rc.1,1.0]',
    ]) {
      expect(rangeProblem(valid)).toBeNull();
    }
    expect(rangeProblem('')).toContain('Give a version range');
    expect(rangeProblem('[2.0,3.0')).toContain('ends with ] or )');
    expect(rangeProblem('(2.0]')).toBe('A range with one version is written [2.0].');
    expect(rangeProblem('[3.0,2.0)')).toContain('contains no versions');
    expect(rangeProblem('[2.0,2.0)')).toContain('contains no versions');
    expect(rangeProblem('[,]')).toContain('needs a lower bound');
    expect(rangeProblem('1.02')).toContain('numbers separated by dots');
    expect(rangeProblem('1.2.3.4.5')).toContain('more than 4 numbers');
  });

  it('says what a range admits in words', () => {
    expect(describeRange('2.0')).toBe('2.0 or higher');
    expect(describeRange('[2.0]')).toBe('exactly 2.0');
    expect(describeRange('[2.0,3.0)')).toBe('2.0 or higher and below 3.0');
    expect(describeRange('(2.0,)')).toBe('above 2.0');
    expect(describeRange('(,3.0]')).toBe('3.0 or lower');
    expect(describeRange('[3.0,2.0)')).toBeNull();
  });

  it('refuses regular expressions RE2 does not run', () => {
    expect(regexProblem('^beta')).toBeNull();
    expect(regexProblem('^(?!rc)')).toContain('Lookarounds');
    expect(regexProblem('(a)\\1')).toContain('backreferences');
    expect(regexProblem('(')).toContain('isn’t a valid');
  });

  it('asks for full Git refs and matches globs across segments only with **', () => {
    expect(refsProblem('refs/heads/main\n\nrefs/tags/v*')).toBeNull();
    expect(refsProblem('  ')).toContain('at least one');
    expect(refsProblem('main')).toBe(
      'Write main as a full ref, such as refs/heads/main for a branch or refs/tags/main for a tag.',
    );
    expect(matchRef('refs/heads/hotfix/**', 'refs/heads/hotfix/a/b')).toBe(true);
    expect(matchRef('refs/heads/hotfix/*', 'refs/heads/hotfix/a/b')).toBe(false);
    expect(matchRef('refs/tags/v?.*', 'refs/tags/v1.4')).toBe(true);
    expect(matchRef('refs/heads/release-[0-9]', 'refs/heads/release-3')).toBe(true);
    expect(matchRef('refs/heads/main', 'refs/heads/main2')).toBe(false);
  });

  it('tries a version or a ref against the rule as filled in', () => {
    const stable = ruleFields({
      kind: 'version',
      config: { range: '[2.0,3.0)', pre_release: '^$' },
    });
    expect(tryRule(stable, '2.4.0')).toEqual({ meets: true, why: '2.4.0 is in the range.' });
    expect(tryRule(stable, '3.0.0')?.why).toBe('3.0.0 is above the range.');
    expect(tryRule(stable, '1.9')?.why).toBe('1.9 is below the range.');
    expect(tryRule(stable, '2.1.0-beta.1')?.meets).toBe(false);
    expect(tryRule(stable, 'latest')?.why).toContain('A range compares versions only');
    expect(tryRule(stable, '')).toBeNull();

    const betas = ruleFields({ kind: 'version', config: { range: '2.0', pre_release: '^beta' } });
    expect(tryRule(betas, '2.1.0-beta.1')?.meets).toBe(true);
    expect(tryRule(betas, '2.1.0')?.why).toBe('It has no pre-release tag matching ^beta.');

    const refs = ruleFields({ kind: 'git_ref', config: { patterns: ['refs/heads/hotfix/**'] } });
    expect(tryRule(refs, 'refs/heads/hotfix/login')?.meets).toBe(true);
    expect(tryRule(refs, 'refs/heads/main')?.why).toBe('refs/heads/main matches none of the refs.');
  });

  it('describes a rule in a sentence', () => {
    const artifacts = [{ id: 'art_api', name: 'api' } as Artifact];
    expect(
      describeRule({ kind: 'version', config: { range: '[2.0,3.0)', pre_release: '^$' } }, []),
    ).toBe('The version is 2.0 or higher and below 3.0, without a pre-release tag');
    expect(
      describeRule(
        { kind: 'version', artifact_id: 'art_api', config: { pattern: '^build-\\d+$' } },
        artifacts,
      ),
    ).toBe('The api Build’s version matches ^build-\\d+$');
    expect(
      describeRule(
        { kind: 'git_ref', config: { patterns: ['refs/heads/main', 'refs/heads/hotfix/**'] } },
        artifacts,
      ),
    ).toBe('Every Build is built from refs/heads/main or refs/heads/hotfix/**');
    expect(
      describeRule(
        { kind: 'git_ref', artifact_id: 'art_gone', config: { patterns: ['refs/heads/main'] } },
        artifacts,
      ),
    ).toBe('A removed artifact’s Build is built from refs/heads/main');
  });
});
