import { describe, expect, it } from "vitest";

import { RingBuffer } from "./ring";

describe("RingBuffer", () => {
  it("keeps items in order below capacity", () => {
    const r = new RingBuffer<number>(5);
    r.push([1, 2]);
    r.push([3]);
    expect(r.length).toBe(3);
    expect(r.toArray()).toEqual([1, 2, 3]);
    expect(r.at(0)).toBe(1);
    expect(r.at(2)).toBe(3);
  });

  it("drops the oldest items past capacity", () => {
    const r = new RingBuffer<number>(3);
    r.push([1, 2, 3]);
    r.push([4, 5]);
    expect(r.length).toBe(3);
    expect(r.toArray()).toEqual([3, 4, 5]);
    expect(r.at(0)).toBe(3);
  });

  it("keeps only the newest items of a batch larger than capacity", () => {
    const r = new RingBuffer<number>(3);
    r.push([1]);
    r.push([2, 3, 4, 5, 6]);
    expect(r.toArray()).toEqual([4, 5, 6]);
  });

  it("rejects indexes outside the items held", () => {
    const r = new RingBuffer<number>(3);
    r.push([1]);
    expect(() => r.at(1)).toThrow(RangeError);
    expect(() => r.at(-1)).toThrow(RangeError);
  });

  it("retains matching items in order, and clears", () => {
    const r = new RingBuffer<number>(4);
    r.push([1, 2, 3, 4, 5, 6]); // holds 3..6
    r.retain((n) => n % 2 === 0);
    expect(r.toArray()).toEqual([4, 6]);
    r.push([7, 8, 9]); // still bounded after retain: 4 falls out
    expect(r.toArray()).toEqual([6, 7, 8, 9]);
    r.clear();
    expect(r.length).toBe(0);
    expect(r.toArray()).toEqual([]);
  });
});
