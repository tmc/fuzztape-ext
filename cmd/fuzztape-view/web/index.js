import { validate, span } from '#records'
import { styles } from '#style'
export { read } from '#records'

function add(parent, tag, cls, content) {
  const el = document.createElement(tag)
  if (cls) el.className = cls
  if (content != null) el.textContent = content
  parent.append(el)
  return el
}
function button(parent, text, click, cls) {
  const el = add(parent, 'button', cls, text)
  el.type = 'button'
  el.onclick = click
  return el
}
function mount(host, cls) {
  const el = document.createElement('div')
  const root = el.attachShadow({ mode: 'open' })
  add(root, 'style', '', styles)
  const body = add(root, 'div', cls)
  host.append(el)
  const resize = new ResizeObserver(() => {
    const selected = body.querySelector('.byte[aria-pressed=true]')
    if (selected) reveal(selected, body.querySelector('.tape'))
  })
  resize.observe(el)
  return {
    body,
    destroy() {
      resize.disconnect()
      body.replaceChildren()
      el.remove()
    },
  }
}
function count(n, unit) {
  return n + ' ' + unit + (n === 1 ? '' : 's')
}
function select(el, yes) {
  el.setAttribute('aria-pressed', String(yes))
}
function reveal(el, frame) {
  if (!el) return
  const a = el.getBoundingClientRect(),
    b = frame.getBoundingClientRect()
  if (a.left < b.left || a.right > b.right) frame.scrollLeft += a.left - b.left - (b.width - a.width) / 2
  if (a.top < b.top || a.bottom > b.bottom) frame.scrollTop += a.top - b.top - (b.height - a.height) / 2
}
function field(parent, label, value, cls = '') {
  if (value == null || value === '') return
  const line = add(parent, 'div', 'field ' + cls)
  add(line, 'span', 'micro', label)
  add(line, 'div', 'value', value)
}

// One column encodes one byte, most significant bit at the top. Limit
// the mounted columns so inspecting a long tape stays responsive.
function drawTape(host, r, go) {
  if (r.kind !== 'execution') {
    add(host, 'p', 'note', 'Report only · input bytes and offsets were not recorded.')
    return () => {}
  }
  const total = r.hex.length / 2
  const tape = add(host, 'div', 'tape')
  const line = add(tape, 'div', 'roll')
  const legend = add(host, 'div', 'legend')
  const detail = add(legend, 'span')
  add(legend, 'span', 'key', 'Hex above · Offset below · MSB first')
  let base = -1,
    cursor = -1
  const tools = add(legend, 'div', 'tools')
  const down = button(tools, '−', () => zoom(-1))
  down.setAttribute('aria-label', 'Zoom out')
  const fit = button(tools, 'Fit', () => zoom(0))
  const up = button(tools, '+', () => zoom(1))
  up.setAttribute('aria-label', 'Zoom in')
  let level = 0
  function zoom(delta) {
    level = delta ? Math.max(-1, Math.min(5, level + delta)) : 0
    down.disabled = level === -1
    up.disabled = level === 5
    fit.textContent = level ? 'Reset' : 'Fit'
    line.style.setProperty('--scale', level < 0 ? '.7' : String(1 + level / 2))
    reveal(line.querySelector('[aria-pressed=true]'), tape)
  }
  let back, ahead, range
  if (total > 128) {
    const pages = add(host, 'div', 'pages')
    back = button(pages, '← Earlier bytes', () => paint(Math.max(0, base - 128)))
    range = add(pages, 'span', 'micro')
    ahead = button(pages, 'Later bytes →', () => paint(base + 128))
  }
  function paint(first) {
    base = first
    if (range) {
      range.textContent = base + '–' + (Math.min(base + 128, total) - 1) + ' / ' + total + ' bytes'
      back.disabled = base === 0
      ahead.disabled = base + 128 >= total
    }
    tape.scrollLeft = 0
    line.replaceChildren()
    let op = -1
    for (let pos = first; pos < Math.min(first + 128, total); pos++) {
      while (op + 1 < r.splits.length && r.splits[op + 1] <= pos) op++
      const hex = r.hex.slice(pos * 2, pos * 2 + 2).toUpperCase()
      const name = r.ops[op]?.name ?? (op < 0 ? 'initialization' : 'unused')
      const index = op
      const col = button(line, '', () => go(index), 'byte')
      col.disabled = !r.ops[index]
      select(col, cursor >= 0 && cursor === index)
      col.dataset.op = index
      if (index >= 0 && r.op === index) col.classList.add('failed')
      if (pos === r.splits[index]) col.classList.add('boundary')
      col.title =
        'Byte ' +
        pos +
        ' · 0x' +
        hex +
        ' · ' +
        parseInt(hex, 16).toString(2).padStart(8, '0') +
        ' · ' +
        name
      col.setAttribute('aria-label', col.title)
      add(col, 'span', 'hex', hex)
      const bits = add(col, 'span', 'bits')
      bits.setAttribute('aria-hidden', 'true')
      for (let bit = 7; bit >= 0; bit--) add(bits, 'i', parseInt(hex, 16) & (1 << bit) ? 'punch' : '')
      add(col, 'span', 'offset', String(pos).padStart(2, '0'))
    }
  }
  return (i) => {
    cursor = i
    const s = span(r, i)
    const pos = s?.start ?? 0
    if (base < 0 || pos < base || pos >= base + 128) paint(Math.max(0, Math.min(pos - 12, total - 128)))
    for (const col of line.children) select(col, i >= 0 && Number(col.dataset.op) === i)
    const value = s
      ? r.hex
          .slice(s.start * 2, Math.min(s.end, s.start + 12) * 2)
          .match(/../g)
          .join(' ')
          .toUpperCase()
      : ''
    detail.textContent = s
      ? 'Byte' +
        (s.start + 1 === s.end ? ' ' + s.start : 's ' + s.start + '–' + (s.end - 1)) +
        '   /   ' +
        value +
        (s.end - s.start > 12 ? ' …' : '') +
        (s.padded ? '   + zero fill' : '')
      : count(total, 'byte') + ' · no operation selected'
    reveal(line.children[pos - base], tape)
  }
}

// Adapter data belongs to the recorded action. Never navigate to a
// recorded URL or install its HTML in the page.
function snapshot(parent, label, view) {
  const box = add(parent, 'div', 'snapshot')
  add(box, 'strong', '', label)
  if (!view) {
    add(box, 'p', 'note', 'No snapshot recorded')
    return
  }
  if (view.title || view.url) add(box, 'p', 'meta', [view.title, view.url].filter(Boolean).join(' · '))
  if (typeof view.screenshot === 'string' && /^[A-Za-z0-9+/]+={0,2}$/.test(view.screenshot)) {
    const zoom = button(box, '', () => select(zoom, zoom.getAttribute('aria-pressed') !== 'true'), 'zoom')
    zoom.title = 'Toggle full size'
    select(zoom, false)
    const image = add(zoom, 'img')
    image.alt = label + ' screenshot'
    image.src = 'data:image/jpeg;base64,' + view.screenshot
  }
  if (view.screen != null || view.cursor || view.size) {
    add(box, 'p', 'meta', [view.size, view.cursor && 'Cursor ' + view.cursor].filter(Boolean).join(' · '))
    add(box, 'pre', 'screen', view.screen || '')
  }
  for (const key of ['text', 'html']) {
    if (!view[key]) continue
    const more = add(box, 'details')
    add(more, 'summary', '', key === 'html' ? 'HTML source' : 'Page text')
    add(more, 'pre', 'value', view[key])
  }
}

function drawOperations(host, r, go) {
  const execution = r.kind === 'execution'
  const grid = add(host, 'div', 'grid')
  const views = add(host, 'div', 'snapshots')
  const table = add(grid, 'div', execution ? 'operations execution' : 'operations')
  const columns = add(table, 'div', 'columns')
  for (const label of ['#', 'Operation', 'Arguments', 'Result']) add(columns, 'span', '', label)
  if (execution) add(columns, 'span', 'range', 'Bytes')
  const list = add(table, 'div', 'list')
  const info = add(grid, 'div', 'info')
  info.setAttribute('aria-live', 'polite')
  const rows = r.ops.map((op, i) => {
    const row = button(list, '', () => go(i), 'row')
    add(row, 'span', 'number', String(i + 1).padStart(2, '0')).title = String(i + 1)
    row.title = [op.name, op.args].filter(Boolean).join(' · ')
    add(row, 'strong', '', op.name)
    add(row, 'span', 'args', op.args)
    const failed = r.phase && r.op === i
    add(
      row,
      'span',
      'outcome ' + (failed ? 'failure' : op.outcome),
      failed ? r.phase + ' failed' : op.outcome,
    )
    if (execution) {
      const { start, end } = span(r, i)
      const range = start + 1 === end ? String(start) : start + '–' + (end - 1)
      add(row, 'span', 'range', range).title = range
    }
    return row
  })
  return (i) => {
    rows.forEach((row, k) => select(row, k === i))
    reveal(rows[i], list)
    info.replaceChildren()
    const op = r.ops[i]
    add(info, 'div', 'micro', 'Operation ' + (i + 1) + ' / ' + r.ops.length)
    const h = add(info, 'h3', '', op.name)
    if (op.args) add(h, 'code', '', op.args)
    field(info, 'Outcome', op.outcome)
    field(info, 'Reason', op.reason)
    const previous = r.ops[i - 1]
    const before = i === 0 ? r.initial : previous?.view
    if (previous?.state !== before?.screen) field(info, 'State before', previous?.state)
    if (op.state !== op.view?.screen) field(info, 'State after', op.state)
    views.replaceChildren()
    if (before || op.view) {
      snapshot(views, 'Before', before)
      snapshot(views, 'After', op.view)
    }
    if (host.classList.contains('component') && r.phase && r.op >= 0) {
      failure(info, r, go).disabled = i === r.op
    }
  }
}

function failure(host, r, go) {
  const warning = add(host, 'div', 'warning')
  add(warning, 'strong', '', r.phase + ' failed at #' + (r.op + 1))
  const message = add(warning, 'div')
  add(message, 'p', '', r.message)
  if (r.site) add(message, 'code', '', r.site)
  return button(warning, 'Go to failure', () => go(r.op), 'jump')
}

function drawReduction(host, original, reduced, choose) {
  const a = original?.ops.length ?? reduced.shrunk_from,
    b = reduced.ops.length
  const head = add(host, 'div', 'head')
  add(head, 'h2', '', 'Shrink comparison')
  add(head, 'span', 'micro', count(Math.abs(a - b), 'operation') + (b > a ? ' added' : ' removed'))
  const rows = [a, b].map((n, i) => {
    const row = button(host, '', () => choose(i), 'compare')
    row.disabled = !original
    add(row, 'strong', '', i ? 'Shrunk' : 'Original')
    const track = add(row, 'span', 'bar')
    const bar = add(track, 'i')
    bar.style.width = (100 * n) / Math.max(1, a, b) + '%'
    if (n > 0 && n <= 80) bar.style.setProperty('--unit', 100 / n + '%')
    add(
      row,
      'span',
      'stats',
      count(n, 'op') +
        (original && original.kind === 'execution' && reduced.kind === 'execution'
          ? ' · ' + count((i ? reduced : original).hex.length / 2, 'byte')
          : ''),
    )
    return row
  })
  if (!original) add(host, 'p', 'note', 'Only the original operation count is available in this report.')
  return (index) => rows.forEach((row, i) => select(row, i === index))
}

// A standalone view and the combined reader share the same seek contract.
function part(host, r, opts, draw) {
  r = validate(r)
  if (!r.ops?.length && draw === drawOperations) throw new TypeError('no recorded operations')
  const m = mount(host, 'component')
  const update = draw(m.body, r, (i) => {
    seek(i)
    opts.onSelect?.(i)
  })
  function seek(i) {
    if (!Number.isInteger(i) || !r.ops?.[i]) throw new RangeError('invalid operation index')
    update(i)
  }
  update(r.ops?.length ? 0 : -1)
  return { seek, destroy: m.destroy }
}
export function tape(host, record, opts = {}) {
  return part(host, record, opts, drawTape)
}
export function operations(host, record, opts = {}) {
  return part(host, record, opts, drawOperations)
}
function pair(a, b) {
  a = validate(a)
  b = validate(b)
  if (![a, b].every((r) => ['execution', 'failure'].includes(r.kind)) || a.test !== b.test)
    throw new TypeError('expected two executions of the same test')
  return [a, b]
}
export function reduction(host, original, reduced, opts = {}) {
  ;[original, reduced] = pair(original, reduced)
  const m = mount(host, 'component')
  const update = drawReduction(m.body, original, reduced, (i) => {
    update(i)
    opts.onSelect?.(i)
  })
  update(0)
  return { destroy: m.destroy }
}

function summary(parent, r) {
  const section = add(parent, 'div', 'summary')
  const title = {
    failure: 'Failure',
    health: r.failed ? 'Health check failed' : 'Health check',
    pass: 'Replay passed',
    rejected: 'Replay rejected · no verdict',
    execution: r.phase ? 'Failure' : 'No recorded operations',
  }
  add(section, 'h2', '', title[r.kind])
  field(section, 'Phase', r.phase)
  field(section, 'Message', r.message)
  field(section, 'Reason', r.reason)
  field(section, 'Summary', r.summary)
  if (r.kind === 'health') {
    for (const note of r.notes || []) field(section, 'Note', note)
    for (const failure of r.failures || []) field(section, 'Failed', failure)
  }
  field(section, 'Site', r.site)
  if (r.kind === 'failure' && !r.ops.length)
    add(section, 'p', 'note', 'No operation trace was recorded.')
}

export function reader(host, original, { reduced, startAtFailure = false, onSelect } = {}) {
  if (reduced) [original, reduced] = pair(original, reduced)
  else original = validate(original)
  const m = mount(host, 'reader')
  const panel = add(m.body, 'div', 'panel')
  let r, cursor, timer, play, prev, next, progress, paint, compare
  function stop() {
    clearTimeout(timer)
    timer = null
    if (play) {
      play.textContent = '▶  Play trace'
      play.setAttribute('aria-pressed', 'false')
    }
  }
  function seek(i) {
    if (!Number.isInteger(i) || !['execution', 'failure'].includes(r.kind) || !r.ops[i])
      throw new RangeError('invalid operation index')
    stop()
    show(i)
  }
  function show(i) {
    cursor = i
    prev.disabled = i === 0
    next.disabled = i === r.ops.length - 1
    progress.textContent = i + 1 + ' / ' + r.ops.length
    paint(i)
    onSelect?.(i, r)
  }
  function tick() {
    if (cursor === r.ops.length - 1) {
      stop()
      return
    }
    timer = setTimeout(() => {
      show(cursor + 1)
      tick()
    }, 1350)
  }
  function choose(index) {
    stop()
    // Compare the failure itself when switching between two failing inputs.
    const atFailure = r ? r.op >= 0 && cursor === r.op : startAtFailure
    r = index ? reduced : original
    panel.replaceChildren()
    compare?.(reduced ? index : 1)
    const hasOps = (r.kind === 'execution' || r.kind === 'failure') && r.ops.length > 0
    const top = add(panel, 'div', 'head')
    const label = add(top, 'div', 'heading')
    add(label, 'h2', '', r.test)
    if (hasOps) add(label, 'span', 'micro', count(r.ops.length, 'op'))
    if (r.kind === 'execution') add(label, 'span', 'micro', count(r.hex.length / 2, 'byte'))
    if (reduced) {
      const switcher = add(top, 'div', 'switcher')
      for (const [i, name] of ['Original', 'Shrunk'].entries()) {
        const b = button(switcher, name, () => {
          choose(i)
          panel.querySelector('[aria-pressed=true]').focus({ preventScroll: true })
        })
        select(b, index === i)
      }
    }
    if (!hasOps) {
      if (r.kind === 'execution') drawTape(panel, r, seek)(-1)
      summary(panel, r)
      if (r.initial) snapshot(panel, 'Initial view', r.initial)
    } else {
      const jump = r.phase && r.op >= 0 ? failure(panel, r, seek) : null
      const inspectTape = drawTape(panel, r, seek)
      const controls = add(panel, 'div', 'controls')
      const group = add(controls, 'div', 'transport')
      play = button(
        group,
        '',
        () => {
          if (timer) {
            stop()
            return
          }
          if (cursor === r.ops.length - 1) show(0)
          play.textContent = 'Ⅱ  Pause'
          play.setAttribute('aria-pressed', 'true')
          tick()
        },
        'play',
      )
      play.disabled = r.ops.length < 2
      stop()
      prev = button(group, '←', () => seek(cursor - 1), 'step')
      prev.setAttribute('aria-label', 'Previous operation')
      progress = add(group, 'span', 'progress')
      next = button(group, '→', () => seek(cursor + 1), 'step')
      next.setAttribute('aria-label', 'Next operation')
      if (!r.phase) add(controls, 'span', 'verdict', 'Execution complete')
      add(controls, 'span', 'hint', '← → Step   ·   Home / End')
      if (r.op === -1) summary(panel, r)
      const inspectOp = drawOperations(panel, r, seek)
      paint = (i) => {
        if (jump) jump.disabled = i === r.op
        inspectTape(i)
        inspectOp(i)
      }
      show(atFailure && r.op >= 0 ? r.op : 0)
    }
    if (r.token || r.replay) {
      const details = add(panel, 'details')
      add(details, 'summary', '', 'Replay details')
      field(details, 'Command', r.replay)
      field(details, 'Token', r.token)
    }
  }
  if (reduced || (original.kind === 'failure' && original.shrunk_from && original.ops.length)) {
    const lower = add(m.body, 'div', 'lower')
    compare = drawReduction(lower, reduced ? original : null, reduced || original, choose)
  }
  choose(0)
  m.body.addEventListener('keydown', (e) => {
    if (e.altKey || e.metaKey || e.ctrlKey || !r.ops?.length) return
    let i
    switch (e.key) {
      case 'ArrowLeft': i = cursor - 1; break
      case 'ArrowRight': i = cursor + 1; break
      case 'Home': i = 0; break
      case 'End': i = r.ops.length - 1; break
      default: return
    }
    e.preventDefault()
    if (r.ops[i]) seek(i)
  })
  return {
    seek,
    destroy() {
      stop()
      m.destroy()
    },
  }
}
