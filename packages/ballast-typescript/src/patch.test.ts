import { buildContent } from './build';
import { patchCodexAgentsMd, patchRuleContent } from './patch';

describe('patch', () => {
  describe('patchRuleContent', () => {
    test('preserves existing markdown sections and appends new canonical sections', () => {
      const existing = `# TypeScript Linting Rules

Custom intro for this repo.

## Your Responsibilities

User customized responsibilities.

## Team Overrides

Keep this section.
`;

      const canonical = `# TypeScript Linting Rules

Canonical intro.

## Your Responsibilities

Canonical responsibilities.

## When Completed

Canonical completion checklist.
`;

      const merged = patchRuleContent(existing, canonical, 'claude');
      expect(merged).toContain('Custom intro for this repo.');
      expect(merged).toContain('User customized responsibilities.');
      expect(merged).toContain('## When Completed');
      expect(merged).toContain('Canonical completion checklist.');
      expect(merged).toContain('## Team Overrides');
      expect(merged).toContain('Keep this section.');
    });

    test('replaces pristine rules wholesale so removed sections do not linger', () => {
      const canonicalOld = buildContent('testing', 'claude', undefined, 'go');
      const canonicalNew = canonicalOld.replace(
        /## Framework Markers[\s\S]*$/,
        ''
      );
      const merged = patchRuleContent(canonicalOld, canonicalNew, 'claude');
      expect(merged).toBe(canonicalNew);
    });

    test('treats a \r\n checkout of a pristine rule as pristine', () => {
      const canonicalOld = buildContent('testing', 'claude', undefined, 'go');
      const crlfExisting = canonicalOld.replace(/\n/g, '\r\n');
      const canonicalNew = canonicalOld.replace(
        /## Framework Markers[\s\S]*$/,
        ''
      );
      const merged = patchRuleContent(crlfExisting, canonicalNew, 'claude');
      expect(merged).toBe(canonicalNew);
    });

    test('merges section-by-section when the rule was user-edited', () => {
      const canonical = buildContent('testing', 'claude', undefined, 'go');
      const edited = canonical + '\n## Team Notes\n\nKeep this.\n';
      const merged = patchRuleContent(edited, canonical, 'claude');
      expect(merged).toContain('## Team Notes');
      expect(merged).toContain('Keep this.');
    });

    test('drops stale repository tool policy section when canonical omits it', () => {
      const existing = `# Rules

Intro.

## Repository Tool Policy

- Check \`.rulesrc.json\` \`tools\` before adding, installing, or running language tooling.

## Keep

Body.
`;
      const canonical = `# Rules

Intro.

## Keep

Body.
`;
      const merged = patchRuleContent(existing, canonical, 'claude');
      expect(merged).not.toContain('Repository Tool Policy');
      expect(merged).toContain('## Keep');
    });

    test('migrates a user-edited legacy todo rule to the consolidation policy', () => {
      const legacy = `Keep \`tasks/todo.md\` aligned with the structured execution template, and make sure outstanding work is resolved or promoted before a PR is completed.

## Issue Format

**Severity:** <Critical|High|Medium|Low>

## Before Creating a PR

When preparing a PR, check \`tasks/todo.md\` for unchecked execution checklist items, unresolved acceptance criteria, missing test evidence, and unfinished outcome notes.

## Important Notes

- \`tasks/todo.md\` is intentionally lowercase.
- \`tasks/todo.md\` may merge into \`main\` as the record of branch work.
- Items promoted to tracked issues should include the issue URL before the PR is merged.
- Team bullet: tag the platform channel on promoted items.

## Team Notes

Keep this team section.
`;
      const canonical = buildContent('tasks', 'claude', 'todo', 'typescript');
      const merged = patchRuleContent(legacy, canonical, 'claude');
      expect(merged).toContain('## PR Consolidation and Cleanup');
      expect(merged).not.toContain('## Before Creating a PR');
      expect(merged).not.toContain('may merge into `main`');
      expect(merged).not.toContain('should include the issue URL');
      expect(merged).not.toContain('<Critical|High|Medium|Low>');
      expect(merged).not.toContain(
        'resolved or promoted before a PR is completed'
      );
      expect(merged).toContain(
        '- `tasks/todo.md` does not merge into the default branch'
      );
      expect(merged).toContain(
        '- Team bullet: tag the platform channel on promoted items.'
      );
      expect(merged).toContain('Keep this team section.');
    });

    test('preserves a user-authored section that reuses the policy heading', () => {
      const existing = `# Rules

## Repository Tool Policy

Our team's own notes about tooling, not Ballast-generated.
`;
      const canonical = `# Rules

Intro.
`;
      const merged = patchRuleContent(existing, canonical, 'claude');
      expect(merged).toContain("Our team's own notes about tooling");
    });

    test('keeps repository tool policy section when canonical still includes it', () => {
      const existing = `# Rules

## Repository Tool Policy

- Existing policy bullets.
`;
      const canonical = `# Rules

## Repository Tool Policy

- Canonical policy bullets.
`;
      const merged = patchRuleContent(existing, canonical, 'claude');
      expect(merged).toContain('## Repository Tool Policy');
    });

    test('preserves existing markdown sections for gemini rules', () => {
      const existing = `# TypeScript Linting Rules

Custom intro for this repo.

## Your Responsibilities

User customized responsibilities.

## Team Overrides

Keep this section.
`;

      const canonical = `# TypeScript Linting Rules

Canonical intro.

## Your Responsibilities

Canonical responsibilities.

## When Completed

Canonical completion checklist.
`;

      const merged = patchRuleContent(existing, canonical, 'gemini');
      expect(merged).toContain('Custom intro for this repo.');
      expect(merged).toContain('User customized responsibilities.');
      expect(merged).toContain('## When Completed');
      expect(merged).toContain('Canonical completion checklist.');
      expect(merged).toContain('## Team Overrides');
      expect(merged).toContain('Keep this section.');
    });

    test('merges frontmatter with user values taking precedence', () => {
      const existing = `---
description: User description
alwaysApply: true
tools:
  read: false
---

Intro.

## Existing

User content.
`;

      const canonical = `---
description: Canonical description
alwaysApply: false
globs:
  - '*.ts'
tools:
  read: true
  write: true
---

Intro.

## Existing

Canonical content.
`;

      const merged = patchRuleContent(existing, canonical, 'cursor');
      expect(merged).toContain('description: User description');
      expect(merged).toContain('alwaysApply: true');
      expect(merged).toContain('globs:');
      expect(merged).toContain('*.ts');
      expect(merged).toContain('  read: false');
      expect(merged).toContain('  write: true');
      expect(merged).toContain('User content.');
    });

    test('ignores dangerous yaml keys while merging frontmatter', () => {
      const existing = `---
description: User description
__proto__:
  polluted: yes
tools:
  read: false
---

## Existing

User content.
`;

      const canonical = `---
description: Canonical description
tools:
  read: true
  write: true
---

## Existing

Canonical content.
`;

      const merged = patchRuleContent(existing, canonical, 'cursor');
      expect(merged).toContain('description: User description');
      expect(merged).not.toContain('__proto__');
      expect(merged).toContain('  read: false');
      expect(merged).toContain('  write: true');
      expect(
        Object.prototype.hasOwnProperty.call(Object.prototype, 'polluted')
      ).toBe(false);
      expect(({} as { polluted?: string }).polluted).toBeUndefined();
    });

    test('falls back to canonical content when existing file is empty', () => {
      const canonical = `# Rule

## Section

Canonical content.
`;

      expect(patchRuleContent('', canonical, 'codex')).toBe(canonical);
    });
  });

  describe('patchCodexAgentsMd', () => {
    test('fills placeholder repository facts from canonical values', () => {
      const existing = [
        '# CLAUDE.md',
        '',
        '## Repository Facts',
        '',
        '- Canonical GitHub repo: `<OWNER/REPO>`',
        '- Primary package manager: `bun`',
        '- Coverage threshold: `<value>`',
        '',
        '## Installed agent rules',
        '',
        'Created by Ballast. Do not edit this section.',
        '',
        '- `.claude/rules/common/docs.md` — Rules for common/docs',
        ''
      ].join('\n');
      const canonical = [
        '# CLAUDE.md',
        '',
        '## Repository Facts',
        '',
        '- Canonical GitHub repo: `acme/widgets`',
        '- Primary package manager: `pnpm`',
        '- Coverage threshold: `<value>`',
        '',
        '## Installed agent rules',
        '',
        'Created by Ballast. Do not edit this section.',
        '',
        '- `.claude/rules/common/docs.md` — Rules for common/docs',
        ''
      ].join('\n');

      const merged = patchCodexAgentsMd(existing, canonical);
      expect(merged).toContain('- Canonical GitHub repo: `acme/widgets`');
      expect(merged).toContain('- Primary package manager: `bun`');
      expect(merged).toContain('- Coverage threshold: `<value>`');
    });

    test('replaces the installed rules section and preserves user content outside it', () => {
      const existing = `# AGENTS.md

Intro line.

## Team Notes

Keep this note.

## Installed agent rules

Read and follow these rule files in \`.codex/rules/\` when they apply:

- \`.codex/rules/old.md\` — Old rule

## Local Notes

Keep this too.
`;

      const canonical = `# AGENTS.md

This file provides guidance to Codex (CLI and app) for working in this repository.

## Installed agent rules

Created by [Ballast](https://github.com/everydaydevopsio/ballast) v9.9.9-test. Do not edit this section.

Read and follow these rule files in \`.codex/rules/\` when they apply:

- \`.codex/rules/typescript-linting.md\` — Linting rule
`;

      const merged = patchCodexAgentsMd(existing, canonical);
      expect(merged).toContain('## Team Notes');
      expect(merged).toContain('Keep this note.');
      expect(merged).toContain('## Local Notes');
      expect(merged).toContain('Keep this too.');
      expect(merged).toMatch(
        /Created by \[Ballast]\(https:\/\/github\.com\/everydaydevopsio\/ballast\) v[0-9A-Za-z._-]+\. Do not edit this section\./
      );
      expect(merged).toContain('`.codex/rules/typescript-linting.md`');
      expect(merged).not.toContain('`.codex/rules/old.md`');
    });

    test('preserves unmanaged installed sections in managed-only mode', () => {
      const existing = `# AGENTS.md

## Installed agent rules

- \`.codex/rules/old.md\` — Team managed rule
`;

      const canonical = `# AGENTS.md

## Installed agent rules

Created by [Ballast](https://github.com/everydaydevopsio/ballast) v9.9.9-test. Do not edit this section.

- \`.codex/rules/typescript-linting.md\` — Linting rule
`;

      const merged = patchCodexAgentsMd(existing, canonical, {
        replaceUnmanagedSections: false
      });
      expect(merged).toContain('`.codex/rules/old.md`');
      expect(merged).toContain('`.codex/rules/typescript-linting.md`');
    });

    test('replaces legacy managed notice in managed-only mode', () => {
      const existing = `# AGENTS.md

## Installed agent rules

Created by Ballast. Do not edit this section.

- \`.codex/rules/old.md\` — Old rule
`;

      const canonical = `# AGENTS.md

## Installed agent rules

Created by [Ballast](https://github.com/everydaydevopsio/ballast) v9.9.9-test. Do not edit this section.

- \`.codex/rules/typescript-linting.md\` — Linting rule
`;

      const merged = patchCodexAgentsMd(existing, canonical, {
        replaceUnmanagedSections: false
      });
      expect(merged).not.toContain('`.codex/rules/old.md`');
      expect(merged).toContain('`.codex/rules/typescript-linting.md`');
    });

    test('normalizes CRLF content before patching installed sections', () => {
      const existing = [
        '# AGENTS.md',
        '',
        '## Team Notes',
        '',
        'Keep this note.',
        '',
        '## Installed agent rules',
        '',
        'Created by [Ballast](https://github.com/everydaydevopsio/ballast) v9.9.9-test. Do not edit this section.',
        '',
        '- `.codex/rules/old.md` — Old rule',
        ''
      ].join('\r\n');
      const canonical = [
        '# AGENTS.md',
        '',
        '## Installed agent rules',
        '',
        'Created by [Ballast](https://github.com/everydaydevopsio/ballast) v9.9.9-test. Do not edit this section.',
        '',
        '- `.codex/rules/typescript-linting.md` — Linting rule',
        ''
      ].join('\r\n');

      const merged = patchCodexAgentsMd(existing, canonical, {
        replaceUnmanagedSections: false
      });
      expect(merged).toContain('## Team Notes\n\nKeep this note.');
      expect(merged).toContain('`.codex/rules/typescript-linting.md`');
      expect(merged).not.toContain('`.codex/rules/old.md`');
      expect(merged).not.toContain('\r\n');
    });

    test('ignores installed-rules headings inside fenced code blocks', () => {
      const existing = `# AGENTS.md

\`\`\`md
## Installed agent rules
\`\`\`

## Installed agent rules

- \`.codex/rules/old.md\` — Old rule
`;

      const canonical = `# AGENTS.md

## Installed agent rules

Created by [Ballast](https://github.com/everydaydevopsio/ballast) v9.9.9-test. Do not edit this section.

- \`.codex/rules/typescript-linting.md\` — Linting rule
`;

      const merged = patchCodexAgentsMd(existing, canonical);
      expect(merged).toContain('```md\n## Installed agent rules\n```');
      expect(merged).toContain('`.codex/rules/typescript-linting.md`');
      expect(merged).not.toContain('`.codex/rules/old.md`');
    });
  });
});
