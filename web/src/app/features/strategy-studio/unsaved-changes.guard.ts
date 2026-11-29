import { CanDeactivateFn } from '@angular/router';

export interface HasUnsavedChanges {
  hasUnsavedChanges(): boolean;
}

export const unsavedChangesGuard: CanDeactivateFn<HasUnsavedChanges> = (
  component,
) => {
  if (!component.hasUnsavedChanges()) {
    return true;
  }
  if (typeof window !== 'undefined' && typeof window.confirm === 'function') {
    return window.confirm(
      'You have unsaved strategy changes. Leave this page anyway? (Your draft is saved locally.)',
    );
  }
  return true;
};
