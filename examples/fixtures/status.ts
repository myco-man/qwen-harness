/**
 * A small fixture for the eval cases that exercise patch generation.
 *
 * It lives in the repo so those cases are self-contained: a case that refs a
 * file outside the tree passes on the author's machine and fails for everyone
 * who clones it, which makes the suite a measure of the author's filesystem
 * rather than of the model.
 *
 * Properties the cases depend on, so change them carefully:
 *   - every declaration starts at column 0, with no leading indentation
 *   - one-line `/** ... *\/` comments, not multi-line blocks
 *   - no defensive checks for fields the types guarantee
 */

export interface Subject {
  readonly health: { current: number; max: number }
  readonly tags: readonly string[]
  readonly fatigue: number
}

export const MAX_FATIGUE = 6

export function hasTag(subject: Subject, tag: string): boolean {
  return subject.tags.includes(tag)
}

/** Idempotent: a tag is present or it is not, and never present twice. */
export function addTag(subject: Subject, tag: string): Subject {
  if (hasTag(subject, tag)) return subject
  return { ...subject, tags: [...subject.tags, tag] }
}

export function removeTag(subject: Subject, tag: string): Subject {
  if (!hasTag(subject, tag)) return subject
  return { ...subject, tags: subject.tags.filter((t) => t !== tag) }
}

export function setFatigue(subject: Subject, level: number): Subject {
  const clamped = Math.max(0, Math.min(MAX_FATIGUE, Math.trunc(level)))
  if (clamped === subject.fatigue) return subject
  return { ...subject, fatigue: clamped }
}

/** Effective maximum, which halves once fatigue reaches the midpoint. */
export function effectiveMax(subject: Subject): number {
  return subject.fatigue >= 4 ? Math.floor(subject.health.max / 2) : subject.health.max
}
