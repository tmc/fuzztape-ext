import { reader, read } from '@tmc/fuzztape-view'

const el = (id) => document.getElementById(id)
const cases = JSON.parse(el('data').textContent)
const ids = ['cache', 'stack', 'counter']
const nav = document.querySelector('nav')
const select = document.querySelector('select')
const inputs = JSON.parse(el('report').textContent)
let view, selected, records, reduced, run
const report = document.createElement('button')
report.textContent = 'Report'
report.hidden = true
report.onclick = () => uploaded()
function showRun(data) {
  const panel = el('run')
  panel.replaceChildren()
  panel.hidden = !data
  if (!data) return
  const line = (label, text) => {
    const row = document.createElement('div')
    const title = document.createElement('strong')
    title.textContent = label
    row.append(title, document.createTextNode(text))
    panel.append(row)
  }
  const captures = (rows) => rows?.map(c =>
    c.collector + ' / ' + c.build + ' · ' +
    (c.available ? 'files present (' + c.unit + ')' : 'coverage unavailable')
  ).join('  |  ') || 'Coverage unavailable'
  line('Discovery', 'Exit status ' + (data.exit ?? 'unknown') +
    (records.length ? '' : ' · No report records. No replay verdict.'))
  line('Cumulative', captures(data.cumulative))
  if (records.length) line('Isolated replay', captures(data.replays[select.selectedIndex]))
}

function open(c, number) {
  view?.destroy()
  const r = c.original
  selected = r
  el('uploaded').hidden = number >= 0 || !r
  el('save').disabled = !r
  document.title = (r?.test || 'Run') + ' · Fuzztape'
  el('source').textContent = [r?.package, r?.source].filter(Boolean).join(' · ')
  showRun(number < 0 ? run : null)
  for (const [i, b] of [...nav.children].entries()) {
    b.setAttribute('aria-pressed', b === report ? number < 0 : i === number)
  }
  el('error').hidden = true
  if (!r) return
  view = reader(el('viewer'), r, {
    reduced: c.reduced,
    startAtFailure: true,
    onSelect: (_, current) => {
      selected = current
    },
  })
}
function demo(i) {
  open(cases[i], i)
  history.replaceState(null, '', '#' + ids[i])
}
for (const [i, c] of cases.entries()) {
  const b = document.createElement('button')
  b.textContent = c.label
  b.title = c.description
  b.onclick = () => demo(i)
  nav.append(b)
}
nav.append(report)
function showReport(rows, small, info) {
  run = info
  records = rows
  reduced = small
  report.hidden = false
  select.replaceChildren()
  for (const [i, r] of rows.entries()) {
    select.add(new Option((i + 1) + ' · ' + r.test + ' · ' + r.kind, i))
  }
  uploaded()
}
function uploaded() {
  const r = records[select.selectedIndex]
  open({ original: r, reduced }, -1)
  history.replaceState(null, '', '#report')
}
select.onchange = uploaded
el('close').onclick = () => demo(0)
el('home').onclick = (e) => {
  e.preventDefault()
  demo(0)
}
el('save').onclick = () => {
  const a = document.createElement('a')
  const url = URL.createObjectURL(
    new Blob([JSON.stringify(selected) + '\n'], { type: 'application/json' }),
  )
  a.href = url
  a.download = 'fuzztape-' + selected.kind + '.jsonl'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 3000)
}
async function load(file) {
  if (!file) return
  try {
    if (file.size > 8 * 1024 * 1024) throw Error('Choose a report smaller than 8 MiB.')
    showReport(read(await file.text()))
  } catch (err) {
    el('error').textContent = 'Could not open report. ' + err.message
    el('error').hidden = false
  }
}
el('file').onchange = (e) => {
  load(e.target.files[0])
  e.target.value = ''
}
el('open').onclick = () => el('file').click()
window.ondragover = (e) => {
  e.preventDefault()
  document.body.classList.add('over')
}
window.ondragleave = () => document.body.classList.remove('over')
window.ondrop = (e) => {
  e.preventDefault()
  document.body.classList.remove('over')
  load(e.dataTransfer.files[0])
}
function follow() {
  if (location.hash === '#report' && records) uploaded()
  else demo(Math.max(0, ids.indexOf(location.hash.slice(1))))
}
window.onhashchange = follow
const initial = location.hash
if (inputs.records || inputs.run) {
  try {
    showReport(inputs.records || [], inputs.reduced, inputs.run)
    if (ids.includes(initial.slice(1))) demo(ids.indexOf(initial.slice(1)))
  } catch (err) {
    demo(0)
    el('error').textContent = 'Could not open report. ' + err.message
    el('error').hidden = false
  }
} else follow()
