export const styles = `
:host {
  display:block; min-width:0; container-type:inline-size;
  --blue:var(--ft-ink,#1845eb); --red:var(--ft-alert,#b42b1b);
  --black:var(--ft-text,#18202b); --muted:var(--ft-muted,#576478);
  --line:var(--ft-rule,#d9dfe6); --paper:var(--ft-paper,#fff);
  --mono:ui-monospace,"SFMono-Regular",Menlo,monospace;
  --tint:color-mix(in srgb,var(--blue) 8%,var(--paper));
  --wash:color-mix(in srgb,var(--line) 24%,var(--paper));
  color:var(--black); font:13px/1.4 system-ui,sans-serif;
}
* {box-sizing:border-box}
button {color:inherit;font:inherit;border:0;cursor:pointer;background:none;padding:0;touch-action:manipulation}
button:disabled {cursor:default}
:focus-visible {outline:2px solid var(--blue);outline-offset:-2px}
h2,h3,p {margin:0}
h2 {font:650 17px/1.4 var(--mono);overflow-wrap:anywhere}
.micro,.legend,.stats,.progress,.hint,.pages,.verdict {font:12px/1.4 var(--mono);color:var(--muted)}
.head,.heading,.legend,.controls,.transport,.switcher,.compare,.pages,.tools,.warning {display:flex;align-items:center;gap:10px}
.head,.controls,.legend,.pages {justify-content:space-between}
.head {padding:10px 0}
.heading {flex-wrap:wrap;row-gap:2px;min-width:0}
.switcher,.tools {border:1px solid var(--line);border-radius:4px;gap:0;overflow:hidden;flex:none}
.switcher button,.tools button {padding:5px 11px;font-size:13px;font-weight:550}
.switcher button+button,.tools button+button {border-left:1px solid var(--line)}
.switcher button:hover,.tools button:enabled:hover,.step:enabled:hover {color:var(--blue);background:var(--wash)}
.switcher [aria-pressed=true] {color:var(--blue);background:var(--tint)}
.warning {border-left:3px solid var(--red);padding:7px 10px;color:var(--red);background:color-mix(in srgb,var(--red) 6%,var(--paper));margin-bottom:10px;overflow-wrap:anywhere}
.warning strong {font-weight:650;white-space:nowrap}
.warning strong:first-letter {text-transform:uppercase}
.warning p,.warning code {font:13px/1.4 var(--mono);white-space:pre-wrap}
.jump {margin-left:auto;font-weight:550;white-space:nowrap;text-decoration:underline}
.jump:disabled {visibility:hidden}
.tape {overflow:auto;scrollbar-width:thin;scrollbar-color:var(--line) transparent}
.roll {--scale:1;display:flex;min-width:calc(100% * var(--scale));width:max-content}
.byte {flex:1;min-width:calc(34px * var(--scale));display:grid;justify-items:stretch;color:var(--black)}
.hex,.offset {text-align:center;font:600 13px/20px var(--mono)}
.offset {color:var(--muted);font-size:11px;font-weight:400}
.bits {display:grid;gap:2px;justify-content:center;padding:5px 0;background:var(--wash);border-left:1px solid var(--line);color:var(--black)}
.bits i {width:5px;height:5px;border-radius:50%;background:var(--line)}
.bits .punch {background:currentColor}
.boundary .bits {border-left-color:var(--muted)}
.byte:disabled {opacity:.55}
.byte:enabled:hover .bits {background:var(--tint)}
.byte.failed .hex,.failure {color:var(--red);font-weight:600}
.byte[aria-pressed=true] .bits {background:var(--blue);color:var(--paper)}
.byte[aria-pressed=true] .bits i:not(.punch) {background:#ffffff45}
.byte[aria-pressed=true] .offset {color:var(--blue);font-weight:700}
.legend {flex-wrap:wrap;gap:4px;white-space:pre-wrap;overflow-wrap:anywhere;margin:3px 0 7px}
.key,.hint {margin-left:auto}
.key {margin-right:8px;font-size:11px}
.tools button {min-width:30px;padding:3px 7px}
.tools button:nth-child(2) {min-width:48px}
.tools button:disabled,.pages button:disabled,.step:disabled,.play:disabled {opacity:.4}
.pages {color:var(--blue);margin-bottom:6px}
.controls {border-top:1px solid var(--line);padding:8px 0;flex-wrap:wrap}
.transport {gap:5px}
.play,.step {border-radius:4px;height:29px;font-weight:550}
.play {min-width:99px;background:var(--blue);color:white;margin-right:4px;white-space:pre}
.play:enabled:hover {filter:brightness(.88)}
.step {border:1px solid var(--line);min-width:33px;font-size:17px}
.progress {color:var(--black);min-width:53px;text-align:center}
.grid {display:grid;grid-template-columns:minmax(0,1.2fr) minmax(0,1fr);gap:14px;align-items:start}
.operations,.info {border:1px solid var(--line);border-radius:4px;overflow:hidden}
.columns,.row {display:grid;grid-template-columns:4ch minmax(0,1fr) minmax(0,1fr) 14ch;align-items:center;gap:8px;padding:5px 10px;text-align:left;font:12px/1.45 var(--mono)}
.execution :is(.columns,.row) {grid-template-columns:4ch minmax(0,1fr) minmax(0,1fr) 14ch 7ch}
.columns,.info>.micro {font:500 12px/1.45 system-ui,sans-serif;color:var(--muted);background:var(--wash);padding:6px 10px;border-bottom:1px solid var(--line)}
.columns {font-family:var(--mono)}
.list {max-height:clamp(260px,40vh,625px);overflow:auto;scrollbar-width:thin}
.row {width:100%;border-bottom:1px solid var(--line)}
.row:last-child {border-bottom:0}
.row:hover {background:var(--wash)}
.row[aria-pressed=true] {background:var(--tint);box-shadow:inset 3px 0 var(--blue)}
.row[aria-pressed=true] strong {color:var(--blue)}
.row strong,.args,.range,.number {overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.number,.range,.applied {color:var(--muted)}
.range {text-align:right}
.info {background:var(--paper);overflow-wrap:anywhere}
.info h3 {font:600 15px/1.4 var(--mono);padding:8px 10px}
.info h3 code {font:400 13px/1.4 var(--mono);margin-left:12px;color:var(--muted)}
.field {display:grid;grid-template-columns:minmax(92px,22%) minmax(0,1fr);gap:8px;border-top:1px solid var(--line);padding:7px 10px;align-items:baseline}
.field .micro {font:12px system-ui,sans-serif}
.value,.note {font:13px/1.5 var(--mono);white-space:pre-wrap;overflow-wrap:anywhere}
.note {color:var(--muted);margin:4px 0}
.lower,details {margin-top:12px;border-top:1px solid var(--line)}
.summary h2 {font:600 15px system-ui,sans-serif;margin:0 0 10px}
summary {cursor:pointer;color:var(--blue);padding:9px 0}
.lower .head {padding:8px 0 4px}
.lower h2,.component .head h2 {font:600 13px system-ui,sans-serif}
.compare {width:100%;padding:3px 0;text-align:left}
.compare strong {width:66px;font-size:12px;font-weight:500}
.compare .stats {width:142px;text-align:right}
.compare[aria-pressed=true] strong,.compare:enabled:hover strong {color:var(--blue);font-weight:650}
.bar {flex:1;background:var(--wash);height:10px}
.bar i {display:block;height:100%;background:linear-gradient(to right,var(--muted) calc(100% - 2px),transparent 0) left /var(--unit,100%) 100%}
.compare[aria-pressed=true] .bar i {--muted:var(--blue)}
.snapshots:not(:empty) {display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px;margin-top:12px}
.snapshot {overflow-wrap:anywhere;padding:10px;border:1px solid var(--line);border-radius:4px}
.snapshot .meta {color:var(--muted);font:12px/1.5 var(--mono);margin-top:4px}
.snapshot details {margin-top:6px}
.snapshot pre {max-height:50vh;overflow:auto}
.screen {background:var(--wash);padding:8px;font:12px/1.35 var(--mono);white-space:pre}
.zoom {display:block;width:100%;max-height:60vh;overflow:auto;cursor:zoom-in;margin:7px 0}
.zoom img {display:block;max-width:100%;margin:auto}
.zoom[aria-pressed=true] {cursor:zoom-out}
.zoom[aria-pressed=true] img {max-width:none}
@media(prefers-reduced-motion:no-preference) {
 .bits,.row,.step,.play {transition:background-color .09s,filter .09s}
 .play:active,.step:active {transform:scale(.97)}
}
@container (max-width:820px) {
 .grid,.snapshots:not(:empty) {grid-template-columns:minmax(0,1fr);gap:8px}
 .list {max-height:clamp(112px,21vh,190px)}
 .info {grid-row:1}
 .warning {flex-wrap:wrap;gap:4px 8px}
 .warning div {order:2;width:100%}
 .key,.hint {display:none}
 .tools button {height:31px}
 .step,.play {height:33px}
 .columns,.row,.execution :is(.columns,.row) {grid-template-columns:4ch minmax(0,1fr) minmax(0,1fr) 14ch;padding:7px;gap:5px}
 .range {display:none}
 .switcher button {padding:7px 8px}
 .heading {gap:0 8px}
 .heading h2 {width:100%;font-size:15px}
 .compare {gap:5px;padding:6px 0}
 .compare .stats {width:126px;font-size:11px}
 .field {padding:5px 8px}
 .value,.warning p {font-size:12px}
 .byte {min-width:calc(30px * var(--scale))}
 .bits {gap:1px}
}
`
