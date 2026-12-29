// Unit tests of the connection strings (web/src/lib/connstrings.js, #797).
//
//   node --test test/ui/connstrings.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { connection, formats, url, splitAddress, proxyCommand, MASK, connectKinds } from '../../web/src/lib/connstrings.js'

const pg = { user: 'app', password: 'p@ss:w/rd', database: 'shop', address: '10.0.0.12:25432' }

test('addresses', () => {
  assert.deepEqual(splitAddress('10.0.0.12:25432'), { host: '10.0.0.12', port: 25432 })
  assert.deepEqual(splitAddress('[fd00::1]:5432'), { host: 'fd00::1', port: 5432 })
  assert.deepEqual(splitAddress(''), { host: '', port: 0 })
})

test('in the cluster and through the proxy', () => {
  const c = connection('postgres', pg)
  assert.equal(c.host, '10.0.0.12'); assert.equal(c.port, 25432)
  const l = connection('postgres', pg, { local: true })
  assert.equal(l.host, '127.0.0.1'); assert.equal(l.port, 5432)
  assert.equal(connection('mysql', pg, { local: true }).port, 3306)
  assert.equal(connection('postgres', pg, { local: true, pool: true }).port, 6432)
  assert.equal(connection('postgres', pg, { pool: true }).port, 25432)
  // A temporary credential: its own user and password.
  const t = connection('postgres', { ...pg, user: 'tmp_ana_1a2b3c', password: undefined }, { password: 'abc' })
  assert.equal(t.user, 'tmp_ana_1a2b3c'); assert.equal(t.password, 'abc')
  // Redis has no user in the credentials: default.
  assert.equal(connection('redis', { password: 'x', address: '10.0.0.1:6379' }).user, 'default')
})

test('URLs escape the password', () => {
  const c = connection('postgres', pg)
  assert.equal(url(c), 'postgres://app:p%40ss%3Aw%2Frd@10.0.0.12:25432/shop')
  assert.equal(url(c, { mask: true }), `postgres://app:${MASK}@10.0.0.12:25432/shop`)
  assert.equal(url(connection('mongodb', pg)), 'mongodb://app:p%40ss%3Aw%2Frd@10.0.0.12:25432/shop?authSource=admin')
  assert.equal(url(connection('redis', { password: 'x', address: '10.0.0.1:6379' })), 'redis://default:x@10.0.0.1:6379/0')
  assert.equal(url(connection('mariadb', pg)), 'mysql://app:p%40ss%3Aw%2Frd@10.0.0.12:25432/shop')
  assert.equal(url(connection('meilisearch', pg)), '')
})

test('tabs per kind', () => {
  const keys = (k, cr = pg) => formats(connection(k, cr)).map((f) => f.key)
  assert.deepEqual(keys('postgres'), ['url', 'cli', 'jdbc', 'prisma', 'python', 'node', 'go', 'rails'])
  assert.deepEqual(keys('mysql'), ['url', 'cli', 'jdbc', 'prisma', 'python', 'node', 'go', 'rails'])
  assert.deepEqual(keys('redis', { password: 'x', address: '10.0.0.1:6379' }), ['url', 'cli', 'python', 'node', 'go', 'rails'])
  assert.deepEqual(keys('mongodb'), ['url', 'cli', 'prisma', 'python', 'node', 'go'])
  assert.deepEqual(keys('s3'), [])
  for (const k of connectKinds) for (const f of formats(connection(k, pg))) assert.ok(f.text && f.label, `${k} ${f.key}`)
})

test('masked text never holds the password', () => {
  for (const k of connectKinds) {
    for (const f of formats(connection(k, pg), { mask: true })) {
      assert.ok(!f.text.includes('p@ss') && !f.text.includes('p%40ss'), `${k} ${f.key}: ${f.text}`)
      if (!(k === 'mongodb' && f.key === 'cli')) assert.ok(f.text.includes(MASK), `${k} ${f.key} shows where the password goes`)
    }
  }
})

test('unmasked text holds it, quoted for its language', () => {
  const by = (k) => Object.fromEntries(formats(connection(k, { ...pg, password: "it's" })).map((f) => [f.key, f.text]))
  const p = by('postgres')
  assert.equal(p.cli, `PGPASSWORD='it'"'"'s' psql -h 10.0.0.12 -p 25432 -U 'app' 'shop'`)
  assert.match(p.jdbc, /\nurl=jdbc\\:postgresql\\:\/\/10\.0\.0\.12\\:25432\/shop\nuser=app\npassword=it's$/)
  assert.match(p.prisma, /DATABASE_URL="postgresql:\/\/app:it's@/)
  assert.match(p.python, /"PASSWORD": "it's"/)
  assert.match(p.python, /postgresql\+psycopg:\/\//)
  assert.match(p.node, /password: "it's"/)
  assert.match(p.rails, /adapter: postgresql/)
  const m = by('mysql')
  assert.match(m.cli, /^MYSQL_PWD='it'"'"'s' mysql -h/)
  assert.match(m.go, /app:it's@tcp\(10\.0\.0\.12:25432\)\/shop\?parseTime=true/)
  assert.match(m.rails, /adapter: mysql2/)
  assert.match(by('mariadb').cli, / mariadb -h/)
  const r = Object.fromEntries(formats(connection('valkey', { password: 'x"y', address: '10.0.0.1:6379' })).map((f) => [f.key, f.text]))
  assert.match(r.cli, /^REDISCLI_AUTH='x"y' valkey-cli -h 10\.0\.0\.1 -p 6379 --user 'default'$/)
  assert.match(r.node, /password: "x\\"y"/)
  // mongosh asks for the password: never in its arguments.
  assert.equal(by('mongodb').cli, `mongosh 'mongodb://app@10.0.0.12:25432/shop?authSource=admin' -p`)
  assert.match(by('mongodb').prisma, /replica set/)
  // Through the tunnel: only that server, not the set's other members.
  assert.match(url(connection('mongodb', pg, { local: true })), /@127\.0\.0\.1:27017\/shop\?authSource=admin&directConnection=true$/)
})

test('JDBC values escaped for .properties', () => {
  const j = formats(connection('mysql', { ...pg, password: 'a=b:c#\\' })).find((f) => f.key === 'jdbc').text
  assert.match(j, /\npassword=a\\=b\\:c\\#\\\\$/)
})

test('proxy command', () => {
  assert.equal(proxyCommand('shop--production--db', 'postgres'), 'flotila proxy shop/production/db -p 5432')
  assert.equal(proxyCommand('shop--production--db', 'postgres', { pool: true }), 'flotila proxy shop/production/db -pool -p 6432')
})
