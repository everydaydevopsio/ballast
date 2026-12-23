import * as fs from 'fs';
import * as path from 'path';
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

    describe('legacy tasks/todo migration', () => {
      const legacyTodo = fs.readFileSync(
        path.resolve(
          __dirname,
          '..',
          '..',
          '..',
          'testdata',
          'legacy-rules',
          'tasks-todo-claude.md'
        ),
        'utf8'
      );
      const canonicalTodo = buildContent(
        'tasks',
        'claude',
        'todo',
        'typescript'
      );

      test('rewrites legacy policy and carries team text into the replacement', () => {
        const merged = patchRuleContent(legacyTodo, canonicalTodo, 'claude');
        for (const stale of [
          '## Before Creating a PR',
          'Do not proceed with the PR until',
          'Triage all unchecked items before creating a PR',
          'may merge into `main`',
          'should include the issue URL',
          '<Critical|High|Medium|Low>',
          'resolved or promoted before a PR is completed'
        ]) {
          expect(merged).not.toContain(stale);
        }
        for (const kept of [
          '- `tasks/todo.md` does not merge into the default branch',
          '- Team bullet: tag the platform channel on promoted items.',
          'Keep this team section.'
        ]) {
          expect(merged).toContain(kept);
        }
        const carried = merged.indexOf(
          'Team requirement: link the design review in the PR description.'
        );
        expect(carried).toBeGreaterThan(
          merged.indexOf('## PR Consolidation and Cleanup')
        );
        expect(carried).toBeLessThan(merged.indexOf('## Important Notes'));
      });

      test('drops the legacy checklist section when it holds no team text', () => {
        const untouched = legacyTodo.replace(
          '\nTeam requirement: link the design review in the PR description.\n',
          ''
        );
        const merged = patchRuleContent(untouched, canonicalTodo, 'claude');
        expect(merged).not.toContain('## Before Creating a PR');
        expect(merged).not.toContain('Team requirement');
      });

      test('rewrites the legacy core invariant in an edited minimal rule', () => {
        const legacyCore = `# Ballast Core Rules

## Invariants

- **Branch TODO triage**: track branch work in \`tasks/todo.md\`; before creating a PR, resolve, promote (to the configured task system), or remove every unchecked item.
- Team invariant: keep it.
`;
        const merged = patchRuleContent(
          legacyCore,
          buildContent('core', 'claude', undefined, 'typescript'),
          'claude'
        );
        expect(merged).not.toContain('Branch TODO triage');
        expect(merged).toContain('**Branch TODO consolidation**');
        expect(merged).toContain(
          'approved durable project artifact when no tracker is configured'
        );
        expect(merged).toContain('retain the TODO until recorded');
        expect(merged).toContain('then delete the file before merge');
        expect(merged).toContain('- Team invariant: keep it.');
      });

      test.each([
        [
          'single line',
          "description: 'Branch-local TODO tracking - manage tasks/todo.md and triage before PR'"
        ],
        [
          'folded plain',
          'description: Branch-local TODO tracking - manage tasks/todo.md and triage\n  before PR'
        ],
        [
          'folded block',
          'description: >-\n  Branch-local TODO tracking - manage tasks/todo.md and triage before\n  PR'
        ],
        [
          'folded double-quoted',
          'description: "Branch-local TODO tracking - manage tasks/todo.md and\n  triage before PR"'
        ],
        [
          'single line with comment',
          "description: 'Branch-local TODO tracking - manage tasks/todo.md and triage before PR' # team note"
        ],
        [
          'plain with comment',
          'description: Branch-local TODO tracking - manage tasks/todo.md and triage before PR # team note'
        ],
        [
          'folded block with indicator comment',
          'description: >- # team note\n  Branch-local TODO tracking - manage tasks/todo.md and triage before\n  PR'
        ],
        [
          'single line with apostrophe comment',
          "description: 'Branch-local TODO tracking - manage tasks/todo.md and triage before PR' # owner's note"
        ],
        [
          'double-quoted with quote in comment',
          'description: "Branch-local TODO tracking - manage tasks/todo.md and triage before PR" # see "PR" notes'
        ]
      ])(
        'replaces a legacy cursor description written %s and keeps team frontmatter',
        (_form, description) => {
          const legacyCursor = `---\n${description}\nalwaysApply: true\n---\n\nTeam body.\n`;
          const merged = patchRuleContent(
            legacyCursor,
            buildContent('tasks', 'cursor', 'todo', 'typescript'),
            'cursor'
          );
          // The YAML writer may fold the long description across lines.
          const flat = merged.replace(/\n\s+/g, ' ');
          expect(flat).not.toContain('triage before PR');
          expect(flat).toContain('consolidate it during the PR');
          expect(merged).toContain('alwaysApply: true');
        }
      );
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
