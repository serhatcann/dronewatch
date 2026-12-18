/**
 * A fixed-capacity buffer that keeps the newest items: pushing past capacity overwrites the
 * oldest. Memory stays bounded however fast lines arrive, and a push copies nothing.
 */
export class RingBuffer<T> {
  private readonly items: (T | undefined)[];
  private start = 0; // index of the oldest item
  private size = 0;

  constructor(readonly capacity: number) {
    this.items = new Array<T | undefined>(capacity);
  }

  get length(): number {
    return this.size;
  }

  /** Appends items in order, dropping the oldest when full. */
  push(items: readonly T[]): void {
    // Of a batch larger than the buffer, only the newest `capacity` items would survive.
    for (const item of items.length > this.capacity ? items.slice(-this.capacity) : items) {
      this.items[(this.start + this.size) % this.capacity] = item;
      if (this.size < this.capacity) this.size++;
      else this.start = (this.start + 1) % this.capacity;
    }
  }

  /** The item at index i, counting from the oldest (0) to the newest (length - 1). */
  at(i: number): T {
    if (i < 0 || i >= this.size) throw new RangeError(`index ${i} out of 0..${this.size - 1}`);
    return this.items[(this.start + i) % this.capacity] as T;
  }

  /** The items, oldest first. */
  toArray(): T[] {
    const out: T[] = [];
    for (let i = 0; i < this.size; i++) out.push(this.at(i));
    return out;
  }

  /** Keeps only the items that pass keep, in order. */
  retain(keep: (item: T) => boolean): void {
    const kept = this.toArray().filter(keep);
    this.clear();
    this.push(kept);
  }

  clear(): void {
    this.items.fill(undefined); // let the dropped items be garbage-collected
    this.start = 0;
    this.size = 0;
  }
}
