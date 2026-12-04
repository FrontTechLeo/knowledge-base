import { hasUnsavedChanges } from './editorState';

export interface DraftEntry {
  key: string;
  kind: 'kb' | 'skill';
  /** For kb: full doc path (e.g. knowledge/guides/foo.md). For skill: skill SKILL.md path (e.g. skills/personal/slug/SKILL.md). */
  targetPath: string;
  /** Display label shown in unsaved lists (e.g. knowledge/guides/foo.md or personal-weekly-report / scripts/collect-weekly.ps1). */
  displayPath: string;
  title?: string;
  scope?: string;
  slug?: string;
  relPath?: string;
  content: string;
  baseContent: string;
  executable?: boolean;
  baseExecutable?: boolean;
  updatedAt: number;
}

export function makeKBDraftKey(docPath: string): string {
  return `kb:${docPath}`;
}

export function makeSkillDraftKey(scope: string, slug: string, relPath: string): string {
  return `skill:${scope}:${slug}:${relPath}`;
}

export function draftStorageKey(userId: number): string {
  return `kb_unsaved_drafts_v1_${userId}`;
}

export function isDraftEntryDirty(entry: DraftEntry): boolean {
  return hasUnsavedChanges({
    content: entry.content,
    savedContent: entry.baseContent,
    executable: entry.executable,
    savedExecutable: entry.baseExecutable,
  });
}

function isValidDraftEntry(item: unknown): item is DraftEntry {
  if (!item || typeof item !== 'object') return false;
  const e = item as Record<string, unknown>;
  return (
    typeof e.key === 'string' &&
    (e.kind === 'kb' || e.kind === 'skill') &&
    typeof e.targetPath === 'string' &&
    typeof e.displayPath === 'string' &&
    typeof e.content === 'string' &&
    typeof e.baseContent === 'string'
  );
}

export function loadDraftsFromStorage(userId: number): Record<string, DraftEntry> {
  try {
    const raw = localStorage.getItem(draftStorageKey(userId));
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (!parsed || typeof parsed !== 'object') return {};
    const result: Record<string, DraftEntry> = {};
    for (const [key, val] of Object.entries(parsed)) {
      if (isValidDraftEntry(val) && isDraftEntryDirty(val)) {
        result[key] = val;
      }
    }
    return result;
  } catch {
    return {};
  }
}

export function saveDraftsToStorage(userId: number, drafts: Record<string, DraftEntry>): void {
  try {
    const entries = Object.values(drafts).filter(isDraftEntryDirty);
    const key = draftStorageKey(userId);
    if (entries.length === 0) {
      localStorage.removeItem(key);
      return;
    }
    const clean: Record<string, DraftEntry> = {};
    for (const e of entries) {
      clean[e.key] = e;
    }
    localStorage.setItem(key, JSON.stringify(clean));
  } catch {
    // ignore storage quota/security errors
  }
}

export function clearDraftsStorage(userId: number): void {
  try {
    localStorage.removeItem(draftStorageKey(userId));
  } catch {
    // ignore storage errors
  }
}

export function formatPageTitle(drafts: DraftEntry[], baseTitle = 'Knowledge Base & Skill Hub'): string {
  if (drafts.length === 0) return baseTitle;
  if (drafts.length === 1) {
    const d = drafts[0];
    const shortName = d.relPath || d.targetPath.split('/').pop() || d.displayPath;
    return `● [未保存: ${shortName}] ${baseTitle}`;
  }
  return `● (${drafts.length} 个未保存) ${baseTitle}`;
}
