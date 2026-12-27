import { linkedSignal, Resource, Signal } from '@angular/core';

/**
 * What a resource last read for `key`, or null before it has read anything. A resource drops its
 * value when reading again fails, which would blank a page that refreshes itself whenever the
 * connection drops for a moment.
 */
export function latest<T>(
  data: Resource<T | undefined>,
  key: () => string | undefined,
): Signal<T | null> {
  return linkedSignal<{ key: string | undefined; value: T | null }, T | null>({
    source: () => ({ key: key(), value: data.hasValue() ? (data.value() as T) : null }),
    computation: (now, before) =>
      now.value ?? (before && before.source.key === now.key ? before.value : null),
  }).asReadonly();
}
