// Windowing for long lists whose rows all have the same height: only the rows in view, plus a
// few on either side, are rendered. With a fixed height, which rows are in view is arithmetic on
// the scroll position, so nothing is measured.

import { type RefObject, useCallback, useSyncExternalStore } from "react";

/**
 * The indexes of the rows to render: those in view, from row `first` for `fitting` rows, plus
 * `overscan` rows either side, within 0..count-1.
 */
export function visibleRows(first: number, fitting: number, count: number, overscan: number): number[] {
  const end = Math.min(count, first + fitting + overscan);
  const start = Math.min(Math.max(0, first - overscan), end);
  return Array.from({ length: end - start }, (_, i) => start + i);
}

/**
 * The rows of a list of `count` rows of `rowHeight` px to render inside the scroll container
 * `ref`. It re-renders only when the first row in view, or the number of rows that fit, changes;
 * not on every scrolled pixel.
 */
export function useVisibleRows(
  ref: RefObject<HTMLElement | null>,
  count: number,
  rowHeight: number,
  overscan: number,
): number[] {
  const subscribe = useCallback(
    (onChange: () => void) => {
      const el = ref.current;
      if (!el) return () => {};
      el.addEventListener("scroll", onChange, { passive: true });
      const resize = new ResizeObserver(onChange);
      resize.observe(el);
      return () => {
        el.removeEventListener("scroll", onChange);
        resize.disconnect();
      };
    },
    [ref],
  );
  const first = useSyncExternalStore(
    subscribe,
    () => Math.floor((ref.current?.scrollTop ?? 0) / rowHeight),
    () => 0,
  );
  const fitting = useSyncExternalStore(
    subscribe,
    () => Math.ceil((ref.current?.clientHeight ?? 0) / rowHeight),
    () => 0,
  );
  return visibleRows(first, fitting, count, overscan);
}
