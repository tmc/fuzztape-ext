// The report and execution formats have different evidence. In particular,
// a replay token and an op count do not give byte boundaries.
function check(ok, message) {
  if (!ok) throw new TypeError(message)
}

function operation(op) {
  check(typeof op?.name === 'string', 'missing operation name')
  check(['applied', 'rejected', 'failed'].includes(op.outcome), 'invalid operation outcome')
  for (const k of ['state', 'args', 'reason'])
    check(op[k] == null || typeof op[k] === 'string', 'invalid operation ' + k)
}

export function validate(r) {
  check(r?.v === 1, 'expected a Fuzztape v1 record')
  check(typeof r.test === 'string', 'missing test name')
  for (const key of ['message', 'site', 'token', 'reason', 'replay', 'package', 'source'])
    check(r[key] == null || typeof r[key] === 'string', 'invalid ' + key)
  switch (r.kind) {
    case 'health':
      check(typeof r.summary === 'string' && typeof r.failed === 'boolean', 'invalid health summary')
      for (const list of [r.notes, r.failures])
        check(
          list == null || (Array.isArray(list) && list.every((x) => typeof x === 'string')),
          'invalid health notes',
        )
      return r
    case 'rejected':
      check(typeof r.reason === 'string', 'missing rejection reason')
    // Fall through. A rejected token can be malformed.
    case 'pass':
      check(r.source === 'replay' && typeof r.token === 'string', 'invalid replay record')
      return r
    case 'failure':
      if (r.ops == null) r = { ...r, ops: [] }
      check(
        ['seed', 'search', 'replay'].includes(r.source) &&
          typeof r.token === 'string' &&
          typeof r.replay === 'string',
        'invalid failure record',
      )
      break
    case 'execution':
      break
    default:
      throw new TypeError('unknown record kind')
  }
  check(Array.isArray(r.ops), 'expected an operation list')
  r.ops.forEach(operation)
  if (r.kind === 'failure' || r.phase != null || r.op != null || r.message != null) {
    check(['init', 'apply', 'check', 'cleanup'].includes(r.phase), 'invalid failure phase')
    check(typeof r.message === 'string' && Number.isInteger(r.op), 'invalid failure details')
    // A report may have no recorded operations when the replay timed out.
    check(
      r.phase === 'init'
        ? r.op === -1
        : r.op >= (r.phase === 'cleanup' ? -1 : 0) &&
            ((!r.ops.length && r.kind === 'failure') || r.op < r.ops.length),
      'invalid failure index',
    )
  }
  if (r.shrunk_from != null)
    check(Number.isInteger(r.shrunk_from) && r.shrunk_from > r.ops.length, 'invalid original count')
  if (r.kind === 'execution') {
    check(
      typeof r.hex === 'string' && r.hex.length % 2 === 0 && !/[^0-9a-f]/i.test(r.hex),
      'invalid input bytes',
    )
    check(
      Array.isArray(r.splits) && [r.ops.length, r.ops.length + 1].includes(r.splits.length),
      'invalid split count',
    )
    r.splits.forEach((v, i) =>
      check(
        Number.isInteger(v) &&
          v >= 0 &&
          (i === 0 || v > r.splits[i - 1]) &&
          (i < r.ops.length ? v < r.hex.length / 2 : v <= r.hex.length / 2),
        'invalid split at ' + i,
      ),
    )
  }
  return r
}

export function read(text) {
  const records = []
  for (const [i, s] of text.split(/\r?\n/).entries()) {
    if (!s.trim()) continue
    try {
      records.push(validate(JSON.parse(s)))
    } catch (err) {
      throw new TypeError('Line ' + (i + 1) + ' · ' + err.message)
    }
  }
  check(records.length, 'The file contains no records.')
  return records
}

export function span(r, i) {
  if (r.kind !== 'execution' || !r.ops[i]) return null
  return {
    start: r.splits[i],
    end: r.splits[i + 1] ?? r.hex.length / 2,
    padded: r.splits[i + 1] == null,
  }
}
