import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { read } from '../web/index.js'
import { span } from '../web/records.js'

const records = [
  { kind: 'health', summary: '100 cases', failed: false },
  { kind: 'pass', source: 'replay', token: 't' },
  { kind: 'rejected', source: 'replay', token: 't', reason: 'wrong test' },
  {
    kind: 'failure',
    source: 'seed',
    phase: 'init',
    op: -1,
    message: 'boom',
    token: 't',
    replay: 'go test',
    ops: [],
  },
  {
    kind: 'failure',
    source: 'search',
    phase: 'check',
    op: 7,
    message: 'deadline',
    token: 't',
    replay: 'go test',
    ops: [],
  },
].map((r) => ({ v: 1, test: 'Demo', ...r }))

test('v1 kinds and missing traces survive CRLF input', () => {
  assert.deepEqual(read(records.map((r) => JSON.stringify(r)).join('\r\n') + '\n'), records)
})
test('a bad line fails the entire import with its physical line number', () => {
  for (const bad of ['{}', '{', '{"v":2,"kind":"health"}', '{"v":1,"test":"a","kind":"other"}'])
    assert.throws(() => read(JSON.stringify(records[0]) + '\n\n' + bad), /Line 3/)
  assert.throws(() => read(' \n'))
})
test('validate offsets and show zero-fill without inventing terminal bytes', () => {
  const r = {
    v: 1,
    test: 'Demo',
    kind: 'execution',
    ops: [{ name: 'a', outcome: 'rejected' }],
    hex: 'aa01',
    splits: [1],
  }
  assert.deepEqual(span(read(JSON.stringify(r))[0], 0), { start: 1, end: 2, padded: true })
  for (const changes of [
    { splits: [] },
    { splits: [0, 0] },
    { splits: [1, 3] },
    { hex: '0z' },
    { hex: 'a' },
    { ops: [{}] },
  ])
    assert.throws(() => read(JSON.stringify({ ...r, ...changes })))
})
test('all demo recordings preserve a failure after shrinking', () => {
  const studies = JSON.parse(
    readFileSync(new URL('../assets/demos.json', import.meta.url), 'utf8'),
  )
  assert.equal(studies.length, 3)
  for (const study of studies) {
    const [a, b] = read([study.original, study.reduced].map((x) => JSON.stringify(x)).join('\n'))
    assert.ok(a.phase && a.phase === b.phase)
    assert.ok(b.ops.length < a.ops.length)
    assert.ok(b.hex.length < a.hex.length)
    assert.ok(a.ops.every((op) => op.state))
  }
})

test('missing failure trace stays empty and a search is not a replay pass', () => {
  for (const ops of [undefined, null]) {
    const [record] = read(JSON.stringify({ ...records[4], ops }))
    assert.deepEqual(record.ops, [])
    assert.equal(record.op, 7)
  }
  assert.throws(() => read(JSON.stringify({ ...records[1], source: 'search' })))
})
