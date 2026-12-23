// Long lists with a big fleet (#550): a page of rows at a time and filters
// that wait for a pause in typing.

// PAGE: rows a long table shows before "Show more".
export const PAGE = 50

// debounced: a value that follows get() once it has not changed for ms.
// Call it while a component initializes (it uses an effect).
export function debounced(get, ms = 150) {
  let value = $state(get())
  $effect(() => {
    const v = get()
    const t = setTimeout(() => (value = v), ms)
    return () => clearTimeout(t)
  })
  return { get current() { return value } }
}

// paged: how many rows of a list to show; reset() when the filter changes.
export function paged(size = PAGE) {
  let limit = $state(size)
  return {
    get limit() { return limit },
    more() { limit += size },
    all(n) { limit = n },
    reset() { limit = size },
  }
}
