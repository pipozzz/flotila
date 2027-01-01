// Unit tests of the form helpers (web/src/lib/forms.js): a command read
// into the form and saved again is the same command.
//
//   node --test test/ui/forms.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { parseCommand, formatCommand } from '../../web/src/lib/forms.js'

test('every command survives the form', () => {
  const script = `set -e
users=$(PGPASSWORD="$POSTGRES_PASSWORD" psql -h "$DB_HOST" -tAc 'select count(*) from users')
if [ "$users" = 0 ]; then
  ./bin/rails runner 'abort "no: #{e.message}"'
fi
exec ./bin/rails server`
  for (const c of [
    [], ['bundle', 'exec', 'sidekiq'], ['sh', '-c', script], ['sh', '-c', 'echo "a b" && echo \'c\''],
    ['a', '', 'b'], ["it's"], ['say "hi"'], ['"'], ["'"], ['\\'], ['\\d+\\s'], ['a\\ b'], ['C:\\dir\\', 'x y\\'],
    ['--x=a b'], ['$HOME `id`'], ['tab\there'], ["'quoted'"], ['"quoted"'],
  ]) assert.deepEqual(parseCommand(formatCommand(c)), c, formatCommand(c))
})

test('words as a shell reads them', () => {
  for (const [s, want] of [
    ['bundle exec "my arg"', ['bundle', 'exec', 'my arg']],
    ["sh -c 'echo \"$A\"'", ['sh', '-c', 'echo "$A"']],
    ['sh -c "echo \\"$A\\""', ['sh', '-c', 'echo "$A"']],
    ['--name="a b" x', ['--name=a b', 'x']],
    ["don't stop", ["don't", 'stop']], // an open quote is a letter
    ['grep \\d+ C:\\dir', ['grep', '\\d+', 'C:\\dir']],
    ['a\\ b', ['a b']],
    ['  a \n b  ', ['a', 'b']],
    ['', []], [undefined, []],
  ]) assert.deepEqual(parseCommand(s), want, s)
})

test('simple commands stay readable', () => {
  assert.equal(formatCommand(['bundle', 'exec', 'my arg']), 'bundle exec "my arg"')
  assert.equal(formatCommand(['sh', '-c', 'echo "$A"']), "sh -c 'echo \"$A\"'")
})
