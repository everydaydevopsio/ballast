import YAML from 'yaml';
import { verifyRuleChecksum } from './build';
import type { Target } from './config';

interface ParsedFrontmatterDocument {
  frontmatter: string | null;
  body: string;
}

interface MarkdownSection {
  heading: string;
  text: string;
}

interface MarkdownSectionRange {
  start: number;
  end: number;
}

interface PatchCodexAgentsMdOptions {
  replaceUnmanagedSections?: boolean;
}

interface ParsedMarkdownBody {
  intro: string;
  sections: MarkdownSection[];
}

const DANGEROUS_YAML_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

function normalizeLineEndings(content: string): string {
  return content.replace(/\r\n/g, '\n');
}

function splitFrontmatterDocument(content: string): ParsedFrontmatterDocument {
  const match = content.match(/^---\r?\n([\s\S]*?)\r?\n---\r?\n?/);
  if (!match || match.index !== 0) {
    return { frontmatter: null, body: content.trimStart() };
  }

  return {
    frontmatter: match[0].trimEnd(),
    body: content.slice(match[0].length).trimStart()
  };
}

function getYamlContent(frontmatter: string): string | null {
  const match = frontmatter.match(/^---\r?\n([\s\S]*?)\r?\n---$/);
  return match ? match[1] : null;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function createSafeRecord(): Record<string, unknown> {
  return Object.create(null) as Record<string, unknown>;
}

// Frontmatter values Ballast once generated whose wording has since changed.
// Compared on the decoded value with whitespace collapsed, so a description
// that a YAML writer folded across lines, or wrote as a block scalar, still
// matches and gives way to the canonical value.
const SUPERSEDED_FRONTMATTER_VALUES: Readonly<
  Record<string, readonly string[]>
> = {
  description: [
    'Branch-local TODO tracking - manage tasks/todo.md and triage before PR'
  ]
};

function collapseWhitespace(value: string): string {
  return value.replace(/\s+/g, ' ').trim();
}

function isSupersededFrontmatterValue(key: string, value: unknown): boolean {
  const legacy = SUPERSEDED_FRONTMATTER_VALUES[key];
  return (
    typeof value === 'string' &&
    legacy !== undefined &&
    legacy.includes(collapseWhitespace(value))
  );
}

function mergeYamlValues(
  canonical: Record<string, unknown>,
  existing: Record<string, unknown>
): Record<string, unknown> {
  const merged = createSafeRecord();

  for (const [key, canonicalValue] of Object.entries(canonical)) {
    if (DANGEROUS_YAML_KEYS.has(key)) {
      continue;
    }
    merged[key] = canonicalValue;
  }

  for (const [key, existingValue] of Object.entries(existing)) {
    if (DANGEROUS_YAML_KEYS.has(key)) {
      continue;
    }
    if (key in merged && isSupersededFrontmatterValue(key, existingValue)) {
      continue;
    }
    const canonicalValue = merged[key];
    merged[key] =
      isPlainObject(canonicalValue) && isPlainObject(existingValue)
        ? mergeYamlValues(canonicalValue, existingValue)
        : existingValue;
  }
  return merged;
}

function mergeFrontmatter(
  existingFrontmatter: string | null,
  canonicalFrontmatter: string | null
): string | null {
  if (!canonicalFrontmatter) return existingFrontmatter;
  if (!existingFrontmatter) return canonicalFrontmatter;

  const existingYaml = getYamlContent(existingFrontmatter);
  const canonicalYaml = getYamlContent(canonicalFrontmatter);
  if (!existingYaml || !canonicalYaml) {
    return existingFrontmatter;
  }

  try {
    const existingParsed = YAML.parse(existingYaml);
    const canonicalParsed = YAML.parse(canonicalYaml);
    if (!isPlainObject(existingParsed) || !isPlainObject(canonicalParsed)) {
      return existingFrontmatter;
    }

    const merged = mergeYamlValues(canonicalParsed, existingParsed);
    return `---\n${YAML.stringify(merged).trimEnd()}\n---`;
  } catch {
    return existingFrontmatter;
  }
}

function parseMarkdownBody(content: string): ParsedMarkdownBody {
  const headingRegex = /^## .*(?:\r?\n|$)/gm;
  const matches = [...content.matchAll(headingRegex)];

  if (matches.length === 0) {
    return { intro: content.trim(), sections: [] };
  }

  const firstMatch = matches[0];
  const firstIndex = firstMatch.index ?? 0;
  const intro = content.slice(0, firstIndex).trim();
  const sections: MarkdownSection[] = [];

  for (let i = 0; i < matches.length; i++) {
    const start = matches[i].index ?? 0;
    const end =
      i + 1 < matches.length
        ? (matches[i + 1].index ?? content.length)
        : content.length;
    const text = content.slice(start, end).trim();
    const heading = text.split(/\r?\n/, 1)[0];
    sections.push({ heading, text });
  }

  return { intro, sections };
}

// Exact lines Ballast once generated whose policy has since changed. A
// user-edited rule keeps its own text through the merge, so these legacy lines
// (frontmatter included) are rewritten in place; any line the user added is
// left alone.
const SUPERSEDED_RULE_LINES: ReadonlyArray<readonly [string, string]> = [
  [
    'Keep `tasks/todo.md` aligned with the structured execution template, and make sure outstanding work is resolved or promoted before a PR is completed.',
    'Keep `tasks/todo.md` aligned with the structured execution template, and consolidate outstanding work into the configured task system during the PR, then delete the file before merge.'
  ],
  [
    'Manage `tasks/todo.md` during branch work. Triage all unchecked items before creating a PR.',
    'Manage `tasks/todo.md` during branch work. Consolidate unchecked items into the task system during the PR, then delete the file before merge.'
  ],
  [
    '- **Branch TODO triage**: track branch work in `tasks/todo.md`; before creating a PR, resolve, promote (to the configured task system), or remove every unchecked item.',
    '- **Branch TODO consolidation**: track branch work in `tasks/todo.md`, one per branch; during the PR, resolve or remove obsolete items, promote still-relevant work to the configured tracker or an approved durable project artifact when no tracker is configured, retain the TODO until recorded, then delete the file before merge.'
  ],
  [
    '**Severity:** <Critical|High|Medium|Low>',
    '**Severity:** <High|Medium|Low>'
  ],
  [
    '- `tasks/todo.md` may merge into `main` as the record of branch work.',
    '- `tasks/todo.md` does not merge into the default branch; the PR description and linked issues are the durable record.'
  ],
  [
    '- Items promoted to tracked issues should include the issue URL before the PR is merged.',
    '- Items promoted to tracked issues must have their issue URLs in the PR description before the PR is merged.'
  ],
  [
    "description: 'Branch-local TODO tracking - manage tasks/todo.md and triage before PR'",
    "description: 'Branch-local TODO tracking - manage tasks/todo.md and consolidate it during the PR'"
  ],
  [
    'description: Branch-local TODO tracking - manage tasks/todo.md and triage before PR',
    'description: Branch-local TODO tracking - manage tasks/todo.md and consolidate it during the PR'
  ]
];

interface SupersededSection {
  heading: string;
  // A line of the generated body; a user-authored section that merely reuses
  // the heading is preserved.
  signature: string;
  // Generated lines to strip. Lines a team added survive and move into
  // carryTo. Without legacyLines the whole section is dropped.
  legacyLines?: readonly string[];
  carryTo?: string;
}

// Ballast-generated sections that canonical output no longer carries.
const SUPERSEDED_SECTIONS: readonly SupersededSection[] = [
  {
    heading: '## Repository Tool Policy',
    signature:
      'Check `.rulesrc.json` `tools` before adding, installing, or running language tooling.'
  },
  {
    heading: '## Before Creating a PR',
    signature:
      'When preparing a PR, check `tasks/todo.md` for unchecked execution checklist items',
    legacyLines: [
      'When preparing a PR, check `tasks/todo.md` for unchecked execution checklist items, unresolved acceptance criteria, missing test evidence, and unfinished outcome notes.',
      'Do not proceed with the PR until each remaining item has been triaged:',
      '1. Resolve it now.',
      '2. Promote it to the configured task system and record the issue link.',
      '3. Remove it only if it is no longer relevant.'
    ],
    carryTo: '## PR Consolidation and Cleanup'
  }
];

function replaceSupersededLines(text: string): string {
  return text
    .split('\n')
    .map((line) => {
      const match = SUPERSEDED_RULE_LINES.find(([legacy]) => line === legacy);
      return match ? match[1] : line;
    })
    .join('\n');
}

// Returns null when the section is not a superseded Ballast section;
// otherwise the team-added text left after stripping generated lines (empty
// when there is none) and where to carry it.
function supersededRemnant(
  section: MarkdownSection
): { remnant: string; carryTo?: string } | null {
  const rule = SUPERSEDED_SECTIONS.find(
    (candidate) =>
      section.heading === candidate.heading &&
      section.text.includes(candidate.signature)
  );
  if (!rule) return null;
  if (!rule.legacyLines) return { remnant: '' };
  const legacy = new Set(rule.legacyLines);
  const remnant = section.text
    .split('\n')
    .slice(1)
    .filter((line) => !legacy.has(line.trimEnd()))
    .join('\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim();
  return { remnant, carryTo: rule.carryTo };
}

function mergeMarkdownBodies(existing: string, canonical: string): string {
  if (!existing.trim()) {
    return canonical.trimEnd() + '\n';
  }

  const existingParsed = parseMarkdownBody(existing);
  const canonicalParsed = parseMarkdownBody(canonical);
  const canonicalHeadings = new Set(
    canonicalParsed.sections.map((section) => section.heading)
  );
  const existingByHeading = new Map(
    existingParsed.sections.map((section) => [section.heading, section.text])
  );

  // Drop stale Ballast-generated sections instead of preserving them like
  // user-authored ones, but carry any team additions into the replacement.
  const carried = new Map<string, string[]>();
  const trailing: string[] = [];
  for (const section of existingParsed.sections) {
    if (canonicalHeadings.has(section.heading)) {
      continue;
    }
    const superseded = supersededRemnant(section);
    if (!superseded) {
      trailing.push(section.text);
      continue;
    }
    if (!superseded.remnant) {
      continue;
    }
    if (superseded.carryTo && canonicalHeadings.has(superseded.carryTo)) {
      const list = carried.get(superseded.carryTo) ?? [];
      list.push(superseded.remnant);
      carried.set(superseded.carryTo, list);
    } else {
      trailing.push(`${section.heading}\n\n${superseded.remnant}`);
    }
  }

  const parts: string[] = [];
  const intro = existingParsed.intro || canonicalParsed.intro;
  if (intro) {
    parts.push(intro);
  }

  for (const section of canonicalParsed.sections) {
    const text = existingByHeading.get(section.heading) ?? section.text;
    const extra = carried.get(section.heading);
    parts.push(extra ? [text, ...extra].join('\n\n') : text);
  }

  parts.push(...trailing);
  return parts.join('\n\n').trimEnd() + '\n';
}

export function patchRuleContent(
  existing: string,
  canonical: string,
  target: Target
): string {
  if (!existing.trim()) {
    return canonical;
  }

  // A rule whose checksum marker still verifies has never been user-edited;
  // replace it wholesale so removed Ballast-generated sections do not linger
  // as preserved "user" sections. Only edited files get the section merge.
  // Verify against normalized line endings so a CRLF checkout (for example
  // via git autocrlf) still counts as pristine.
  if (verifyRuleChecksum(normalizeLineEndings(existing))) {
    return canonical;
  }
  existing = replaceSupersededLines(normalizeLineEndings(existing));

  switch (target) {
    case 'cursor':
    case 'opencode': {
      const existingDoc = splitFrontmatterDocument(existing);
      const canonicalDoc = splitFrontmatterDocument(canonical);
      const frontmatter = mergeFrontmatter(
        existingDoc.frontmatter,
        canonicalDoc.frontmatter
      );
      const body = mergeMarkdownBodies(existingDoc.body, canonicalDoc.body);
      return frontmatter ? `${frontmatter}\n\n${body}` : body;
    }
    case 'claude':
    case 'codex':
    case 'gemini':
      return mergeMarkdownBodies(existing, canonical);
    default:
      return canonical;
  }
}

function findMarkdownSectionRanges(
  content: string,
  heading: string
): MarkdownSectionRange[] {
  const lines = content.split(/\r?\n/);
  const targetHeading = `## ${heading}`;
  let inFence = false;
  let offset = 0;
  const headings: Array<{ line: string; start: number }> = [];

  for (const line of lines) {
    if (line.startsWith('```')) {
      inFence = !inFence;
    }
    if (!inFence && line.startsWith('## ')) {
      headings.push({ line, start: offset });
    }
    offset += line.length + 1;
  }

  return headings
    .map((item, index) => ({
      heading: item.line,
      start: item.start,
      end:
        index + 1 < headings.length ? headings[index + 1].start : content.length
    }))
    .filter((range) => range.heading === targetHeading)
    .map(({ start, end }) => ({ start, end }));
}

function findMarkdownSectionRange(
  content: string,
  heading: string
): MarkdownSectionRange | null {
  return findMarkdownSectionRanges(content, heading)[0] ?? null;
}

function hasBallastManagedNotice(section: string): boolean {
  return (
    (section.includes('Created by [Ballast]') ||
      section.includes('Created by Ballast.')) &&
    section.includes('Do not edit this section.')
  );
}

const REPOSITORY_FACT_LINE_PATTERN = /^- ([^:`]+): `([^`]*)`$/;

function isPlaceholderFactValue(value: string): boolean {
  return value.startsWith('<') && value.endsWith('>');
}

/**
 * Fill still-unfilled `<placeholder>` fact lines in the existing Repository
 * Facts section with discovered values from the canonical section. Lines a
 * user has populated are never touched, and facts discovery could not resolve
 * stay as placeholders.
 */
function fillPlaceholderRepositoryFacts(
  existing: string,
  canonical: string
): string {
  const existingRange = findMarkdownSectionRange(existing, 'Repository Facts');
  const canonicalRange = findMarkdownSectionRange(
    canonical,
    'Repository Facts'
  );
  if (!existingRange || !canonicalRange) {
    return existing;
  }

  const discovered = new Map<string, string>();
  for (const line of canonical
    .slice(canonicalRange.start, canonicalRange.end)
    .split('\n')) {
    const match = line.match(REPOSITORY_FACT_LINE_PATTERN);
    if (!match || isPlaceholderFactValue(match[2])) {
      continue;
    }
    discovered.set(match[1], line);
  }
  if (discovered.size === 0) {
    return existing;
  }

  const lines = existing
    .slice(existingRange.start, existingRange.end)
    .split('\n')
    .map((line) => {
      const match = line.match(REPOSITORY_FACT_LINE_PATTERN);
      if (!match || !isPlaceholderFactValue(match[2])) {
        return line;
      }
      return discovered.get(match[1]) ?? line;
    });
  return (
    existing.slice(0, existingRange.start) +
    lines.join('\n') +
    existing.slice(existingRange.end)
  );
}

export function patchCodexAgentsMd(
  existing: string,
  canonical: string,
  options: PatchCodexAgentsMdOptions = {}
): string {
  if (!existing.trim()) {
    return normalizeLineEndings(canonical);
  }

  existing = normalizeLineEndings(existing);
  canonical = normalizeLineEndings(canonical);
  const replaceUnmanagedSections = options.replaceUnmanagedSections ?? true;
  let next = fillPlaceholderRepositoryFacts(existing, canonical);
  for (const heading of ['Installed agent rules', 'Installed skills']) {
    const canonicalRange = findMarkdownSectionRange(canonical, heading);
    if (!canonicalRange) {
      continue;
    }

    const canonicalSection = canonical
      .slice(canonicalRange.start, canonicalRange.end)
      .trimEnd();
    const existingRange =
      findMarkdownSectionRanges(next, heading).find((range) => {
        if (replaceUnmanagedSections) {
          return true;
        }
        return hasBallastManagedNotice(next.slice(range.start, range.end));
      }) ?? null;

    if (!existingRange) {
      next = `${next.trimEnd()}\n\n${canonicalSection}\n`;
      continue;
    }

    next =
      (
        `${next.slice(0, existingRange.start).trimEnd()}\n\n` +
        `${canonicalSection}\n\n` +
        `${next.slice(existingRange.end).trimStart()}`
      ).trimEnd() + '\n';
  }

  return next;
}
