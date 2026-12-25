// Counts in UI text: plural(1, 'app') = "1 app", plural(3, 'app') = "3 apps",
// plural(2, 'entry', 'entries') = "2 entries". word(n, …) is the word alone.
export const word = (n, one, many = one + 's') => (n === 1 ? one : many)
export const plural = (n, one, many) => `${n} ${word(n, one, many)}`
