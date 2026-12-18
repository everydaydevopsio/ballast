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
// user-edited rule keeps its own sections through the merge, so these legacy
// lines are rewritten in place; any line the user added is left alone.
const SUPERSEDED_RULE_LINES: ReadonlyArray<readonly [string, string]> = [
  [
    'Keep `tasks/todo.md` aligned with the structured execution template, and make sure outstanding work is resolved or promoted before a PR is completed.',
    'Keep `tasks/todo.md` aligned with the structured execution template, and consolidate outstanding work into the configured task system during the PR, then delete the file before merge.'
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
  ]
];

// Ballast-generated sections that canonical output no longer carries, keyed
// by heading and a line of the generated body, so a user-authored section
// that merely reuses the heading is preserved.
const SUPERSEDED_SECTIONS: ReadonlyArray<readonly [string, string]> = [
  [
    '## Repository Tool Policy',
    'Check `.rulesrc.json` `tools` before adding, installing, or running language tooling.'
  ],
  [
    '## Before Creating a PR',
    'When preparing a PR, check `tasks/todo.md` for unchecked execution checklist items'
  ]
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

function isSupersededSection(section: MarkdownSection): boolean {
  return SUPERSEDED_SECTIONS.some(
    ([heading, signature]) =>
      section.heading === heading && section.text.includes(signature)
  );
}

function mergeMarkdownBodies(existing: string, canonical: string): string {
  if (!existing.trim()) {
    return canonical.trimEnd() + '\n';
  }
  existing = replaceSupersededLines(normalizeLineEndings(existing));

  const existingParsed = parseMarkdownBody(existing);
  const canonicalParsed = parseMarkdownBody(canonical);
  const canonicalHeadings = new Set(
    canonicalParsed.sections.map((section) => section.heading)
  );
  const existingByHeading = new Map(
    existingParsed.sections.map((section) => [section.heading, section.text])
  );

  const parts: string[] = [];
  const intro = existingParsed.intro || canonicalParsed.intro;
  if (intro) {
    parts.push(intro);
  }

  for (const section of canonicalParsed.sections) {
    parts.push(existingByHeading.get(section.heading) ?? section.text);
  }

  for (const section of existingParsed.sections) {
    if (canonicalHeadings.has(section.heading)) {
      continue;
    }
    // Drop stale Ballast-generated sections instead of preserving them like
    // user-authored ones (for example the tool policy, which moved to the
    // target manifest, and the pre-consolidation PR checklist).
    if (isSupersededSection(section)) {
      continue;
    }
    parts.push(section.text);
  }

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
