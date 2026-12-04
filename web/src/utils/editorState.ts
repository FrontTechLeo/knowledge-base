export function normalizeLineEndings(text: string): string {
  return text.replace(/\r\n/g, '\n');
}

export function hasUnsavedChanges(params: {
  content: string;
  savedContent: string;
  executable?: boolean;
  savedExecutable?: boolean;
  isBinary?: boolean;
}): boolean {
  if (params.isBinary) return false;
  if (normalizeLineEndings(params.content) !== normalizeLineEndings(params.savedContent)) {
    return true;
  }
  if (params.executable !== undefined || params.savedExecutable !== undefined) {
    return Boolean(params.executable) !== Boolean(params.savedExecutable);
  }
  return false;
}
