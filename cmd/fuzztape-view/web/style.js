export const styles = `
:host { display:block; min-width:0; --blue:var(--ft-ink,#1845eb); --red:var(--ft-alert,#bf3618);
  --black:var(--ft-text,#13161b); --muted:var(--ft-muted,#5c5c59); --line:var(--ft-rule,#d7d7cd);
  --paper:var(--ft-paper,#fffdf5); --mono:ui-monospace,"SFMono-Regular",Menlo,monospace;
  color:var(--black);font:16px/1.42 "Helvetica Neue",Helvetica,Arial,sans-serif; container-type:inline-size }
* { box-sizing:border-box }
button { color:inherit; font:inherit; border:0; cursor:pointer; background:none; padding:0; touch-action:manipulation }
button:disabled {cursor:default}
:focus-visible {outline:3px solid #e25a29;outline-offset:-3px}
h2,h3,p {margin:0}
h2 {font-size:23px;letter-spacing:-.045em;line-height:1.2;overflow-wrap:anywhere}
.micro,.hex,.offset,.number,.args,.outcome,.key,.stats,.progress,.legend,.verdict { font:13px/1.4 var(--mono);color:var(--muted) }
.micro,.verdict {font-size:12px; text-transform:uppercase; letter-spacing:.065em}
.head,.heading,.legend,.controls,.transport,.switcher,.compare {display:flex;align-items:center;gap:14px}
.head,.controls,.legend {justify-content:space-between}
.head {margin-bottom:15px}
.switcher {background:#eae9e1;border-radius:8px;padding:3px;gap:0}
.switcher button {font-size:14px;font-weight:550;padding:6px 16px;border-radius:6px}
.switcher button:hover {color:var(--blue)}
.switcher [aria-pressed=true] {background:var(--paper);box-shadow:0 1px 3px #13161b25;color:var(--blue)}
.tape {overflow:auto;scrollbar-width:thin;scrollbar-color:var(--line) transparent}
.roll {--scale:1;display:flex;min-width:calc(100% * var(--scale));width:max-content}
.byte {flex:1;min-width:calc(44px * var(--scale));display:grid;justify-items:stretch;position:relative}
.hex,.offset {display:block;text-align:center;font-weight:550}
.hex {padding:0 0 6px;color:var(--black);font-size:14px}
.offset {padding:6px 0 0;font-size:11px;font-weight:450}
.bits {display:grid;gap:3px;justify-content:center;padding:11px 0;background:var(--blue);
 box-shadow:inset -1px 0 #ffffff30;position:relative}
.bits:after {content:'';position:absolute;inset:0;pointer-events:none;opacity:.11;background:radial-gradient(#fff 20%,transparent 30%) 0 0/3px 3px}
.byte:disabled .bits {background:#797974}
.byte[aria-pressed=true] .bits {background:var(--red)}
.byte[aria-pressed=true] :is(.hex,.offset) {color:var(--red);font-weight:750}
.byte:enabled:hover .bits {filter:brightness(1.17)}
.byte:first-child .bits {border-radius:9px 0 0 9px}
.byte:last-child .bits {border-radius:0 9px 9px 0}
.bits i {display:block;width:9px;height:9px;border-radius:50%;border:1px solid #ffffff59}
.bits i.punch {background:var(--paper);border:none}
.legend {margin-top:8px;font-size:12px;white-space:pre-wrap;flex-wrap:wrap;gap:4px}
.key {font-size:12px;margin-left:auto;margin-right:10px}
.tools,.pages {display:flex;gap:4px;align-items:center}
.tools button {border:1px solid var(--line);border-radius:6px;min-width:34px;height:30px;font:500 16px/1 system-ui;color:var(--black)}
.tools button:nth-child(2) {font-size:13px;min-width:52px}
.tools button:enabled:hover {border-color:var(--blue)}
.tools button:disabled,.pages button:disabled {opacity:.5}
.pages {justify-content:space-between;margin-top:8px;font-size:13px;color:var(--blue)}
.controls {margin:18px 0;padding:17px 0;border-block:1px solid var(--line)}
.transport {gap:8px}
.play,.step {font-weight:550; border-radius:7px;height:39px}
.play {min-width:128px; background:var(--blue);color:white;font-size:15px;margin-right:6px;white-space:pre}
.play:enabled:hover {filter:brightness(.85)}
.step {border:1px solid var(--line);min-width:42px;font-size:20px}
.step:hover:enabled {border-color:var(--blue);color:var(--blue)}
.step:disabled,.play:disabled {opacity:.4}
.progress {color:var(--black);min-width:55px;text-align:center}
.verdict {font-weight:600}
.failure {color:var(--red)}
.verdict:before {content:"";display:inline-block;width:9px;height:9px;background:currentColor;border-radius:50%;margin-right:9px}
.grid {display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:clamp(16px,3cqw,48px);align-items:start}
.list {max-height:278px;overflow:auto;scrollbar-width:thin}
.row {width:100%;display:grid;grid-template-columns:28px minmax(0,1fr) minmax(0,1fr) auto;align-items:center;gap:9px;padding:11px 14px; text-align:left;border-bottom:1px solid var(--line)}
.row:hover {background:#1845eb0b}
.row[aria-pressed=true] {background:var(--blue);color:white;border-color:transparent;border-radius:6px}
.row[aria-pressed=true] span {color:#fff}
.row strong,.args {overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.row strong {font-size:16px}
.outcome {font-size:12px}
.info {padding:18px 22px;border:1px solid var(--line);background:var(--paper);border-radius:10px;overflow-wrap:anywhere}
.info .micro {color:var(--blue)}
.info h3 {font-size:30px;letter-spacing:-.05em;margin:6px 0 14px}
.info h3 code {font-size:17px;margin-left:13px;font-weight:400;letter-spacing:0;color:var(--muted)}
.field {display:grid;grid-template-columns:minmax(90px,23%) 1fr;gap:8px;border-top:1px solid var(--line);padding:10px 0;align-items:baseline}
.field .micro {color:var(--muted);font-size:11px}
.value,.note {font:13px/1.6 var(--mono);white-space:pre-wrap;overflow-wrap:anywhere}
.note {color:var(--muted);margin-top:12px}
.jump {color:var(--blue);font-weight:550;font-size:14px;padding:10px 0 2px}
.jump:hover {text-decoration:underline}
.warning {border-left:3px solid var(--red);padding:6px 12px;color:var(--red);margin:10px 0;background:#f55c1910}
.warning p {font-size:15px}
.warning strong {text-transform:capitalize}
.lower,details,.summary {margin-top:24px;padding-top:20px;border-top:1px solid var(--line)}
.summary h2 {margin-bottom:14px}
summary {cursor:pointer;color:var(--blue);padding-bottom:12px}
.compare {width:100%;padding:10px 0;text-align:left}
.compare strong {width:76px;font-size:14px}
.compare .stats {width:160px;text-align:right}
.compare[aria-pressed=true] strong,.compare:enabled:hover strong {color:var(--blue)}
.bar {flex:1;background:#e8e7dd;height:20px}
.bar i {display:block;height:100%;background:linear-gradient(to right,var(--blue) calc(100% - 2px),transparent 0) left /var(--unit,100%) 100%}
.compare:nth-of-type(2) .bar i {--blue:var(--red)}
@media(prefers-reduced-motion:no-preference) {
 button,.bits {transition:color .14s,background-color .18s,filter .16s}
 .play:active,.step:active {transform:scale(.96)}
 .info h3,.warning {animation:arrive .18s ease-out}
 @keyframes arrive {from{opacity:.3;transform:translateY(4px)}}
}
@container (max-width:680px) {
 .grid {grid-template-columns:minmax(0,1fr)}
 .key {display:none}
 .tools button {height:34px}
 .info {grid-row:1}
 .list {max-height:218px}
 .controls {flex-wrap:wrap;gap:12px}
 .heading {display:grid;gap:2px}
 .head {gap:6px}
 h2 {font-size:21px}
 .micro {font-size:11px}
 .switcher button {padding:8px 11px;font-size:13px}
 .byte {min-width:34px}
 .bits {gap:2px}
 .bits i {width:8px;height:8px}
 .compare {gap:6px}
 .compare .stats {width:127px;font-size:12px}
 .play {min-width:110px}
 .info {padding:16px}
 .row {padding-inline:10px}
 .field {grid-template-columns:82px minmax(0,1fr)}
 .transport {flex:1;justify-content:space-between}
 .verdict {font-size:11px}
}
`
