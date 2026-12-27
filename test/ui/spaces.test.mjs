// The spaces the UI build keeps (web/spaces.js). Needs web/node_modules.
//   node --test test/ui/spaces.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { keepSpaces } from '../../web/spaces.js'

const sp = "{' '}"
for (const [name, from, to] of [
  ['a block after text', '<p>{a}{#if b} by {b}{/if}</p>', `<p>{a}{#if b}${sp}by {b}{/if}</p>`],
  ['an else', '<p>{a}{#if b}x{:else} none{/if}</p>', `<p>{a}{#if b}x{:else}${sp}none{/if}</p>`],
  ['an element after text', '<p>{a}<span> of 100</span></p>', `<p>{a}<span>${sp}of 100</span></p>`],
  ['the end of a block', '<p>{#if a}{a} · {/if}b</p>', `<p>{#if a}{a} ·${sp}{/if}b</p>`],
  ['an each', '<p>{#each l as x} {x}, {/each}</p>', `<p>{#each l as x}${sp}{x},${sp}{/each}</p>`],
  ['a component', '<C> text</C>', `<C>${sp}text</C>`],
  ['line breaks', '<p>\n  text\n</p>', null],
  ['spaces beside an expression', '<p>{a}{#if b} {b} {/if}c</p>', `<p>{a}{#if b}${sp}{b}${sp}{/if}c</p>`],
  ['spaces alone', '<p>{#if b} {/if}</p>', null],
  ['indented', '<div>\n  <b>x</b>\n</div>', null],
  ['verbatim', '<pre> x </pre><option> y</option>', null],
  ['scripts and attributes', '<script>let a = (x) => x > 1</script>\n<p title=" x " onclick={() => a > 1}>y</p>', null],
]) {
  test(name, () => assert.equal(keepSpaces(from), to ?? from))
}
