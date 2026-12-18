import { describe, expect, it } from "vitest";

import { visibleRows } from "./visible-rows";

describe("visibleRows", () => {
  it("renders the rows in view plus the overscan on either side", () => {
    // Scrolled to row 10 with 5 rows fitting: rows 10..14 in view, 2 extra each side.
    expect(visibleRows(10, 5, 100, 2)).toEqual([8, 9, 10, 11, 12, 13, 14, 15, 16]);
  });

  it("stops at the top and the bottom of the list", () => {
    expect(visibleRows(0, 3, 100, 2)).toEqual([0, 1, 2, 3, 4]);
    expect(visibleRows(97, 5, 100, 2)).toEqual([95, 96, 97, 98, 99]);
  });

  it("renders the whole list when it is shorter than the view", () => {
    expect(visibleRows(0, 20, 3, 5)).toEqual([0, 1, 2]);
  });

  it("renders nothing for an empty list, or before the container has a size", () => {
    expect(visibleRows(0, 10, 0, 5)).toEqual([]);
    expect(visibleRows(0, 0, 100, 0)).toEqual([]);
  });

  it("renders nothing, rather than a reversed range, when the list shrank below the scroll position", () => {
    // A filter shrank the list; the next scroll event (the browser clamps the position) fixes it.
    expect(visibleRows(500, 5, 100, 2)).toEqual([]);
  });
});
