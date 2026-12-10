function findCopyMountRoot(container?: HTMLElement | null): HTMLElement {
  if (container && container.isConnected) return container;
  const activeDialog = document.activeElement?.closest?.('dialog[open]') as HTMLElement | null;
  if (activeDialog) return activeDialog;
  const openDialogs = document.querySelectorAll('dialog[open]');
  if (openDialogs.length > 0) {
    return openDialogs[openDialogs.length - 1] as HTMLElement;
  }
  return document.body;
}

function legacyCopySynchronously(text: string, container?: HTMLElement | null): boolean {
  const prevFocused = document.activeElement as HTMLElement | null;
  const mountRoot = findCopyMountRoot(container);
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.setAttribute('readonly', '');
  textarea.style.cssText =
    'position:fixed;inset-block-start:0;inset-inline-start:-9999px;width:1px;height:1px;opacity:0;pointer-events:none;';
  mountRoot.appendChild(textarea);

  try {
    textarea.focus({ preventScroll: true });
    textarea.select();
    textarea.setSelectionRange(0, text.length);
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    textarea.remove();
    try {
      prevFocused?.focus?.({ preventScroll: true });
    } catch {
      // ignore focus restoration errors
    }
  }
}

export async function copyTextToClipboard(
  text: string,
  container?: HTMLElement | null,
): Promise<boolean> {
  if (!text) return false;
  const canUseAsyncClipboard =
    typeof navigator !== 'undefined' &&
    typeof navigator.clipboard?.writeText === 'function' &&
    (typeof window === 'undefined' || window.isSecureContext);

  if (canUseAsyncClipboard) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand fallback
    }
  }

  return legacyCopySynchronously(text, container);
}
