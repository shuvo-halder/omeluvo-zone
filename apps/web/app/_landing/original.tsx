// @ts-nocheck
"use client";
// Faithful port of Shuvo's approved original design (Omeluvo_Zone.html):
// same markup, CSS (scoped in landing.css) and animation JS, with copy
// adjusted from game-server to BYOS VPS panel and CTAs wired to real routes.
import { useEffect, useRef } from "react";

const HTML = "\n\n<header class=\"nav-shell\">\n  <nav class=\"nav\" aria-label=\"Main\">\n    <a class=\"brand\" href=\"#top\"><span class=\"mark\" aria-hidden=\"true\">Z</span><span>Omeluvo Zone<small>ZONE.OMELUVO.ONLINE</small></span></a>\n    <div class=\"nav-links\">\n      <a href=\"#panel\">Panel</a><a href=\"#features\">Features</a><a href=\"#security\">Security</a><a href=\"/templates\">Templates</a><a href=\"/pricing\">Pricing</a><a href=\"/faq\">FAQ</a>\n    </div>\n    <a class=\"nav-links\" href=\"/login\" style=\"margin-left:6px\"><span style=\"padding:9px 13px;font-weight:600;color:var(--muted)\">Log in</span></a><a class=\"nav-cta\" href=\"/register\">Get started free</a>\n    <button class=\"burger\" id=\"burger\" aria-expanded=\"false\" aria-controls=\"mobileMenu\" aria-label=\"Open menu\">\u2630</button>\n  </nav>\n  <div class=\"mobile-menu\" id=\"mobileMenu\">\n    <a href=\"#panel\">Panel preview</a><a href=\"#features\">Features</a><a href=\"#security\">Security</a><a href=\"/templates\">Templates</a><a href=\"/pricing\">Pricing</a><a href=\"/faq\">FAQ</a><a href=\"/login\">Log in</a><a href=\"/register\">Get started free</a>\n  </div>\n</header>\n\n<main id=\"top\">\n  <!-- HERO -->\n  <div class=\"hero\">\n    <canvas id=\"dots\" aria-hidden=\"true\"></canvas>\n    <div class=\"wrap hero-inner\">\n      <span class=\"eyebrow\"><span class=\"dot pulse\"></span> zone.omeluvo.online</span>\n      <h1>All your <span class=\"rot\" id=\"rotWord\">WordPress</span> servers. One zone.</h1>\n      <p class=\"hero-sub\">Omeluvo Zone brings <span class=\"hl-a\">your own VPS</span>, <span class=\"hl-c\">one-click apps</span>, websites and databases into a single control panel. Connect a server you already own \u2014 every app runs in its own <b>isolated container</b>, start it, watch it, back it up, all from one place.</p>\n      <div class=\"hero-ctas\">\n        <a class=\"btn btn-primary\" href=\"/register\">Start free \u2014 connect your VPS</a>\n        <a class=\"btn btn-ghost\" href=\"#panel\">Try the panel preview \u2193</a>\n      </div>\n      <div class=\"domain-bar\">\n        <span class=\"prompt\" aria-hidden=\"true\">\u279c</span>\n        <code id=\"domainText\">https://zone.omeluvo.online</code>\n        <button class=\"copy-btn\" id=\"copyBtn\" type=\"button\">Copy</button>\n      </div>\n      <p class=\"hero-note\">Free for 1 VPS \u00b7 Ubuntu, Debian & RHEL-family 9 \u00b7 Bangla support \u00b7 bKash/Nagad and card.</p>\n    </div>\n  </div>\n\n  <!-- PANEL PREVIEW -->\n  <section class=\"panel-section\" id=\"panel\" aria-label=\"Interactive panel preview\">\n    <div class=\"wrap\">\n      <div class=\"tabs\" role=\"tablist\" aria-label=\"Panel views\">\n        <button class=\"tab\" role=\"tab\" aria-selected=\"true\" data-pane=\"pane-console\" id=\"tab-console\">Live Console</button>\n        <button class=\"tab\" role=\"tab\" aria-selected=\"false\" data-pane=\"pane-perf\" id=\"tab-perf\">Performance</button>\n        <button class=\"tab\" role=\"tab\" aria-selected=\"false\" data-pane=\"pane-files\" id=\"tab-files\">File Manager</button>\n        <button class=\"tab\" role=\"tab\" aria-selected=\"false\" data-pane=\"pane-tpl\" id=\"tab-tpl\">Templates</button>\n      </div>\n\n      <div class=\"dash-wrap\">\n        <div class=\"dash\">\n          <div class=\"dash-top\">\n            <span class=\"win-dots\" aria-hidden=\"true\"><i style=\"background:#ff6b7a\"></i><i style=\"background:#ffc24d\"></i><i style=\"background:#2ee6a8\"></i></span>\n            <span class=\"crumb\">Omeluvo Zone &nbsp;\u203a&nbsp; <b id=\"crumbView\">Live Console</b></span>\n            <span class=\"dash-search\">\u2315 Search the zone\u2026</span>\n          </div>\n          <div class=\"dash-body\">\n            <aside class=\"side\" aria-label=\"Panel menu\">\n              <span class=\"side-label\">Zone</span>\n              <a href=\"#panel\" class=\"active\"><span class=\"ico\">\u25a6</span> Overview</a>\n              <a href=\"#panel\"><span class=\"ico\">\u25a4</span> My VPS</a>\n              <a href=\"/templates\"><span class=\"ico\">\u2b21</span> Templates</a>\n              <a href=\"#panel\"><span class=\"ico\">\u25c8</span> Databases</a>\n              <span class=\"side-label\">Manage</span>\n              <a href=\"#security\"><span class=\"ico\">\u26e8</span> Security</a>\n              <a href=\"#panel\"><span class=\"ico\">\u21ba</span> Backups</a>\n              <a href=\"#panel\"><span class=\"ico\">\u2261</span> Audit log</a>\n              <div class=\"side-foot\"><b><span class=\"dot pulse\"></span> VPS \u00b7 dhaka-01</b>Agent connected \u00b7 all systems nominal.</div>\n            </aside>\n\n            <div class=\"dash-main\">\n              <div class=\"dash-head\">\n                <div><h2>Welcome to your zone</h2><p>A quick look at everything running under one roof.</p></div>\n                <div class=\"head-stats\">\n                  <div class=\"hs\"><small>Running</small><b id=\"runningCount\">3 of 4</b></div>\n                  <div class=\"hs\"><small>VPS health</small><b class=\"green\">Healthy</b></div>\n                  <div class=\"hs\"><small>Panel</small><b>v1 preview</b></div>\n                </div>\n              </div>\n\n              <!-- CONSOLE PANE -->\n              <div class=\"pane active\" id=\"pane-console\" role=\"tabpanel\" aria-labelledby=\"tab-console\">\n                <div class=\"server-grid\">\n                  <div class=\"card\">\n                    <h3>Apps on your VPS</h3><p class=\"card-sub\">Pick an app to focus its console.</p>\n                    <div id=\"serverList\"></div>\n                  </div>\n                  <div class=\"card\">\n                    <h3 id=\"consoleTitle\">wordpress-01 \u00b7 console</h3>\n                    <p class=\"card-sub\">Live output stream \u2014 type <span class=\"mono\">help</span> and press Enter.</p>\n                    <div class=\"console\" id=\"consoleBox\" aria-live=\"polite\"></div>\n                    <form class=\"console-form\" id=\"consoleForm\">\n                      <input id=\"consoleInput\" type=\"text\" placeholder=\"Type a command\u2026 (try: help, status, uptime)\" autocomplete=\"off\" aria-label=\"Console command\">\n                      <button class=\"small-btn\" type=\"submit\">Send</button>\n                    </form>\n                    <div class=\"power-row\">\n                      <button class=\"small-btn start\" id=\"btnStart\" type=\"button\">\u25b6 Start</button>\n                      <button class=\"small-btn\" id=\"btnRestart\" type=\"button\">\u21ba Restart</button>\n                      <button class=\"small-btn stop\" id=\"btnStop\" type=\"button\">\u25a0 Stop</button>\n                    </div>\n                  </div>\n                </div>\n              </div>\n\n              <!-- PERFORMANCE PANE -->\n              <div class=\"pane\" id=\"pane-perf\" role=\"tabpanel\" aria-labelledby=\"tab-perf\">\n                <div class=\"gauges\" id=\"gauges\"></div>\n                <div class=\"card chart-card\">\n                  <h3>Resource usage \u2014 last 24 hours</h3>\n                  <p class=\"card-sub\">CPU and memory across the zone, sampled hourly.</p>\n                  <svg viewBox=\"0 0 720 220\" role=\"img\" aria-label=\"Line chart of CPU and memory usage over 24 hours\">\n                    <defs>\n                      <linearGradient id=\"fillCpu\" x1=\"0\" y1=\"0\" x2=\"0\" y2=\"1\">\n                        <stop offset=\"0\" stop-color=\"#00d4ff\" stop-opacity=\".35\"/><stop offset=\"1\" stop-color=\"#00d4ff\" stop-opacity=\"0\"/>\n                      </linearGradient>\n                    </defs>\n                    <g stroke=\"rgba(120,170,255,.14)\"><line x1=\"40\" y1=\"30\" x2=\"700\" y2=\"30\"/><line x1=\"40\" y1=\"85\" x2=\"700\" y2=\"85\"/><line x1=\"40\" y1=\"140\" x2=\"700\" y2=\"140\"/><line x1=\"40\" y1=\"195\" x2=\"700\" y2=\"195\"/></g>\n                    <path d=\"M40,168 L110,150 L180,158 L250,118 L320,128 L390,88 L460,102 L530,72 L600,96 L660,80 L700,88 L700,195 L40,195 Z\" fill=\"url(#fillCpu)\"/>\n                    <polyline points=\"40,168 110,150 180,158 250,118 320,128 390,88 460,102 530,72 600,96 660,80 700,88\" fill=\"none\" stroke=\"#00d4ff\" stroke-width=\"3\" stroke-linejoin=\"round\" stroke-linecap=\"round\"/>\n                    <polyline points=\"40,150 110,142 180,146 250,132 320,136 390,120 460,126 530,112 600,120 660,114 700,118\" fill=\"none\" stroke=\"#087bff\" stroke-width=\"3\" stroke-linejoin=\"round\" stroke-linecap=\"round\"/>\n                    <g fill=\"#64799e\" font-family=\"JetBrains Mono,monospace\" font-size=\"11\"><text x=\"40\" y=\"214\">00:00</text><text x=\"320\" y=\"214\">12:00</text><text x=\"655\" y=\"214\">now</text></g>\n                  </svg>\n                  <div class=\"legend\"><span><i style=\"background:#00d4ff\"></i>CPU</span><span><i style=\"background:#087bff\"></i>Memory</span></div>\n                </div>\n              </div>\n\n              <!-- FILES PANE -->\n              <div class=\"pane\" id=\"pane-files\" role=\"tabpanel\" aria-labelledby=\"tab-files\">\n                <div class=\"path-bar\">/home/container/<b>wordpress-01</b>/</div>\n                <div id=\"fileList\"></div>\n                <p class=\"card-sub\" style=\"margin-top:6px\">Edit configs in the browser or upload files \u2014 confined to the app volume, no SSH needed.</p>\n              </div>\n\n              <!-- TEMPLATES PANE -->\n              <div class=\"pane\" id=\"pane-tpl\" role=\"tabpanel\" aria-labelledby=\"tab-tpl\">\n                <div class=\"mini-grid\" id=\"miniTpl\"></div>\n              </div>\n\n            </div>\n          </div>\n        </div>\n      </div>\n    </div>\n  </section>\n\n  <!-- CAPABILITIES -->\n  <section class=\"section alt\" id=\"features\">\n    <div class=\"wrap\">\n      <div class=\"sec-head\">\n        <span class=\"kicker\">Why a zone</span>\n        <h2>One panel for everything you run</h2>\n        <p>Websites, automations, side projects and databases usually live in five different places. Omeluvo Zone keeps them side by side on your VPS \u2014 each in its own container, all behind one login.</p>\n      </div>\n      <article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u2b21</div><h3>Container isolation</h3><p>Every app gets its own container with its own CPU, memory and disk limits. One noisy workload can't starve the rest of the zone.</p><div class=\"tag\">DOCKER-BASED \u00b7 PER-SERVER LIMITS</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"cubes\" data-label=\"CONTAINERS\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u26a1</div><h3>One-click templates</h3><p>Pick an app, name it, press deploy. Ports, volumes and startup commands are wired up for you in seconds.</p><div class=\"tag\">APPS \u00b7 AUTOMATION \u00b7 DATA</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"terminal\" data-label=\"DEPLOY\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u25a4</div><h3>Live console & files</h3><p>Watch logs stream in real time, send commands, and edit configs or upload files without ever touching SSH.</p><div class=\"tag\">WEBSOCKET CONSOLE \u00b7 SFTP</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"logs\" data-label=\"LIVE LOG\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u21ba</div><h3>Backups & schedules</h3><p>Snapshot an app before an update, schedule backups at quiet hours, and restore in a couple of clicks.</p><div class=\"tag\">SNAPSHOTS \u00b7 CRON TASKS</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"backup\" data-label=\"SNAPSHOT\" aria-hidden=\"true\"><pre></pre></div></div></article>\n    </div>\n  </section>\n\n  <!-- SECURITY / INSTALLATION / UPDATES -->\n  <section class=\"section\" id=\"security\">\n    <div class=\"wrap\">\n      <div class=\"sec-head center\">\n        <span class=\"kicker\">Panel security</span>\n        <h2>Locked down at every layer</h2>\n        <p>Your VPS is only as safe as the panel that controls it. Omeluvo Zone is designed with defence in depth from day one \u2014 then installed in minutes and updated without drama.</p>\n      </div>\n      <div class=\"subhead\"><h3>Security</h3><span class=\"mono\">06 LAYERS</span></div>\n      <article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u26e8</div><h3>Two-factor authentication</h3><p>TOTP-based 2FA with single-use recovery codes, so a leaked password alone never opens the zone. Codes flip every thirty seconds.</p><div class=\"tag\">TOTP \u00b7 RECOVERY CODES</div></div><div class=\"arow-art\"><div class=\"ascii amber\" data-ascii=\"flap\" data-label=\"TOTP \u00b7 2FA\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u25c8</div><h3>Hardened sessions</h3><p>Session tokens are hashed at rest, expire with inactivity, and can be revoked per device at any time.</p><div class=\"tag\">HASHED TOKENS \u00b7 REVOCATION</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"matrix\" data-label=\"SESSION HASH\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u26bf</div><h3>Granular permissions</h3><p>Invite teammates to one VPS without handing over the whole zone \u2014 console, files and power are separate grants, and every path is checked.</p><div class=\"tag\">TEAM ROLES</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"maze\" data-label=\"PERMISSIONS\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u2b21</div><h3>Container isolation</h3><p>Workloads run unprivileged in separate containers and networks, so a compromised app stays in its box and nothing spreads.</p><div class=\"tag\">UNPRIVILEGED \u00b7 SEGMENTED</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"life\" data-label=\"ISOLATION\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u21ba</div><h3>Encrypted backups</h3><p>Scheduled snapshots are encrypted before they leave the VPS, with restore points you can verify byte for byte.</p><div class=\"tag\">ENCRYPTED AT REST</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"helix\" data-label=\"ENCRYPTED\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u2261</div><h3>Audit logs</h3><p>Every start, stop, file edit and permission change is recorded \u2014 who did what, and when, swept continuously.</p><div class=\"tag\">FULL ACTION HISTORY</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"radar\" data-label=\"AUDIT SCAN\" aria-hidden=\"true\"><pre></pre></div></div></article>\n      <div class=\"subhead\" id=\"install\"><h3>Installation</h3><span class=\"mono\">06 STEPS</span></div>\n      <article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u2b07</div><h3>Install in one command</h3><p>A single command connects your VPS \u2014 the agent installs Docker, registers itself and appears in your panel.</p><div class=\"tag\">ONE COMMAND \u00b7 LINUX</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"install\" data-label=\"INSTALL\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u25a6</div><h3>Sized to your VPS</h3><p>The agent reports CPU, memory and disk first, then tunes container limits so nothing is over-committed.</p><div class=\"tag\">CPU \u00b7 RAM \u00b7 DISK AWARE</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"meters\" data-label=\"RESOURCES\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u25d4</div><h3>Health checks from boot</h3><p>Every service reports a live gauge. If a check dips, the panel tells you before your visitors notice.</p><div class=\"tag\">LIVE GAUGES \u00b7 ALERTS</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"gauge\" data-label=\"HEALTH\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u2318</div><h3>A tidy file tree</h3><p>App files, configs and backups live in predictable volumes \u2014 no mystery paths, no hunting for files.</p><div class=\"tag\">PREDICTABLE LAYOUT</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"tree\" data-label=\"FILE TREE\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u25ce</div><h3>VPS in one orbit</h3><p>Add more servers and they join the same panel, each app placed on the VPS with room to spare.</p><div class=\"tag\">MULTI-VPS READY</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"solar\" data-label=\"NODE ORBITS\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u29d7</div><h3>Minutes, not weekends</h3><p>Provisioning is timed and visible, grain by grain \u2014 most apps are answering requests before the kettle boils.</p><div class=\"tag\">FAST PROVISIONING</div></div><div class=\"arow-art\"><div class=\"ascii amber\" data-ascii=\"hourglass\" data-label=\"PROVISIONING\" aria-hidden=\"true\"><pre></pre></div></div></article>\n      <div class=\"subhead\" id=\"updates\"><h3>Updates</h3><span class=\"mono\">06 HABITS</span></div>\n      <article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u25a5</div><h3>Rollouts you can watch</h3><p>Updates roll out app by app with live bars for each stage, so a bad build never takes the whole zone down at once.</p><div class=\"tag\">STAGED ROLLOUTS</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"barchart\" data-label=\"ROLLOUT\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u223f</div><h3>Zero-downtime restarts</h3><p>Traffic waves are drained and refilled smoothly while containers restart underneath \u2014 visitors barely feel it.</p><div class=\"tag\">GRACEFUL DRAIN</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"waveform\" data-label=\"TRAFFIC\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u27a4</div><h3>Rolling replacements</h3><p>New containers glide in beside the old ones, pass their checks, and only then take over the port.</p><div class=\"tag\">BLUE-GREEN STYLE</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"glider\" data-label=\"ROLLING\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u25a4</div><h3>A release board, not a gamble</h3><p>Every version is listed like a departure board \u2014 scheduled, rolling, done \u2014 with one-click rollback if a train runs late.</p><div class=\"tag\">VERSIONED \u00b7 REVERSIBLE</div></div><div class=\"arow-art\"><div class=\"ascii amber\" data-ascii=\"departure\" data-label=\"RELEASE BOARD\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow\"><div class=\"arow-text\"><div class=\"f-ico\">\u25a6</div><h3>Rollback through the noise</h3><p>If an update misbehaves, restore the last known-good snapshot and cut through the static in one click.</p><div class=\"tag\">INSTANT ROLLBACK</div></div><div class=\"arow-art\"><div class=\"ascii \" data-ascii=\"static\" data-label=\"ROLLBACK\" aria-hidden=\"true\"><pre></pre></div></div></article>\n<article class=\"arow rev\"><div class=\"arow-text\"><div class=\"f-ico\">\u25cf</div><h3>Restarts with momentum</h3><p>Scheduled restarts hand energy from one app to the next, staggered so the VPS never spikes all at once.</p><div class=\"tag\">STAGGERED RESTARTS</div></div><div class=\"arow-art\"><div class=\"ascii green\" data-ascii=\"cradle\" data-label=\"RESTARTS\" aria-hidden=\"true\"><pre></pre></div></div></article>\n    </div>\n  </section>\n\n  <!-- NETWORK MAP -->\n  <section class=\"section alt\" id=\"network\">\n    <div class=\"wrap\">\n      <div class=\"sec-head center\">\n        <span class=\"kicker\">Zone network</span>\n        <h2>Your VPS, wherever it lives</h2>\n        <p>Connect a VPS from any provider, in any country \u2014 the agent dials out to the panel, so no inbound panel port is needed.</p>\n      </div>\n      <div class=\"ascii world-banner\" data-ascii=\"worldmap\" data-label=\"CONNECTED VPS \u00b7 WORLDWIDE\" aria-hidden=\"true\"><pre></pre></div>\n      <div class=\"net-stats\">\n        <div class=\"net-stat\"><b data-count=\"5\">5</b><span>Supported OS families</span></div>\n        <div class=\"net-stat\"><b data-count=\"10\">10</b><span>One-click apps</span></div>\n        <div class=\"net-stat\"><b data-count=\"4\">4</b><span>App families</span></div>\n        <div class=\"net-stat\"><b><span data-count=\"99.9\" data-dec=\"1\">99.9</span>%</b><span>Uptime target</span></div>\n      </div>\n    </div>\n  </section>\n\n  <!-- CTA -->\n  <section class=\"section\" style=\"padding-top:20px\">\n    <div class=\"wrap\">\n      <div class=\"cta-box\"><canvas class=\"cta-scene\" id=\"ctaScene\" aria-hidden=\"true\"></canvas>\n        <h2>Your servers deserve one home.</h2>\n        <p>Omeluvo Zone lives at <span class=\"mono\" style=\"color:var(--cyan)\">zone.omeluvo.online</span> \u2014 a single dark panel for your VPS, apps, websites and databases. Free for your first VPS.</p>\n        <div class=\"hero-ctas\" style=\"margin-top:0\">\n          <a class=\"btn btn-primary\" href=\"/register\">Create your free account</a>\n          <a class=\"btn btn-ghost\" href=\"/login\">Log in</a>\n        </div>\n      </div>\n    </div>\n  </section>\n</main>\n\n<footer>\n  <div class=\"wrap\">\n    <div class=\"foot-grid\">\n      <div class=\"foot-brand\">\n        <a class=\"brand\" href=\"#top\"><span class=\"mark\" aria-hidden=\"true\">Z</span><span>Omeluvo Zone<small>ZONE.OMELUVO.ONLINE</small></span></a>\n        <p>All your VPS, apps, websites and databases \u2014 one zone, one login, zero terminal gymnastics.</p>\n      </div>\n      <div><h4>Panel</h4><a href=\"#panel\">Live console</a><a href=\"#panel\">Performance</a><a href=\"#panel\">File manager</a><a href=\"/templates\">Templates</a></div>\n      <div><h4>Product</h4><a href=\"#features\">Features</a><a href=\"#security\">Security</a><a href=\"/pricing\">Pricing</a><a href=\"/faq\">FAQ</a></div>\n      <div><h4>Zone</h4><a href=\"#top\">zone.omeluvo.online</a><a href=\"/register\">Get started</a><a href=\"/login\">Log in</a></div>\n    </div>\n    <div class=\"foot-bottom\">\n      <span>\u00a9 2026 Omeluvo Zone. Built for zone.omeluvo.online.</span>\n      <span class=\"mono\"><span class=\"dot\" style=\"display:inline-block;vertical-align:middle;margin-right:7px\"></span>panel live \u00b7 v0.6</span>\n    </div>\n  </div>\n</footer>\n\n";

export function OriginalLanding() {
  const ref = useRef<HTMLDivElement>(null);
  const ran = useRef(false);
  useEffect(() => {
    if (ran.current || !ref.current) return;
    ran.current = true;

    "use strict";
    var $=function(s,c){return (c||document).querySelector(s)};
    var $$=function(s,c){return Array.prototype.slice.call((c||document).querySelectorAll(s))};
    var reduced=window.matchMedia("(prefers-reduced-motion: reduce)").matches;

    /* mobile menu */
    var burger=$("#burger"),menu=$("#mobileMenu");
    burger.addEventListener("click",function(){
      var open=menu.classList.toggle("open");
      burger.setAttribute("aria-expanded",open?"true":"false");
      burger.textContent=open?"✕":"☰";
    });
    $$("#mobileMenu a").forEach(function(a){a.addEventListener("click",function(){
      menu.classList.remove("open");burger.setAttribute("aria-expanded","false");burger.textContent="☰";
    })});

    /* rotating hero word — pixel/glitch scramble reveal */
    var words=["WordPress","n8n","Nextcloud","website","database"],wi=0,rot=$("#rotWord");
    var glyphs="!<>-_\\/[]{}=+*^?#01▓▒░";
    function scrambleTo(word){
      if(reduced){rot.textContent=word;return}
      rot.classList.add("glitching");
      var frame=0,total=Math.max(10,word.length*2);
      var iv=setInterval(function(){
        frame++;
        var shown=Math.floor(word.length*frame/total),out="";
        for(var i=0;i<word.length;i++){
          if(word[i]===" "){out+=" ";continue}
          out+= i<shown?word[i]:glyphs[Math.floor(Math.random()*glyphs.length)];
        }
        rot.textContent=out;
        if(frame>=total){clearInterval(iv);rot.textContent=word;rot.classList.remove("glitching")}
      },42);
    }
    if(!reduced){setInterval(function(){wi=(wi+1)%words.length;scrambleTo(words[wi])},2900);}

    /* copy domain */
    var copyBtn=$("#copyBtn");
    copyBtn.addEventListener("click",function(){
      var text=$("#domainText").textContent.trim();
      function done(){copyBtn.textContent="Copied ✓";setTimeout(function(){copyBtn.textContent="Copy"},1800)}
      if(navigator.clipboard&&navigator.clipboard.writeText){navigator.clipboard.writeText(text).then(done,done)}
      else{var ta=document.createElement("textarea");ta.value=text;document.body.appendChild(ta);ta.select();try{document.execCommand("copy")}catch(e){}document.body.removeChild(ta);done()}
    });

    /* ================= Pixel scenery (hero + CTA) ================= */
    function prand(n){var x=Math.sin(n*127.1+311.7)*43758.5453;return x-Math.floor(x)}
    var heroCanvas=$("#dots"),ctaCanvas=$("#ctaScene");
    var mouseX=0,mouseY=0,heroVisible=true,ctaVisible=false;
    function fitCanvas(cv){
      var r=cv.parentElement.getBoundingClientRect();
      cv.width=Math.max(160,Math.floor(r.width/3));
      cv.height=Math.max(90,Math.floor(r.height/3));
    }
    function drawCube(ctx,x,y,s,face,top,side){
      ctx.fillStyle=top;ctx.beginPath();
      ctx.moveTo(x,y-s);ctx.lineTo(x+s,y-s/2);ctx.lineTo(x,y);ctx.lineTo(x-s,y-s/2);ctx.closePath();ctx.fill();
      ctx.fillStyle=face;ctx.beginPath();
      ctx.moveTo(x-s,y-s/2);ctx.lineTo(x,y);ctx.lineTo(x,y+s);ctx.lineTo(x-s,y+s/2);ctx.closePath();ctx.fill();
      ctx.fillStyle=side;ctx.beginPath();
      ctx.moveTo(x+s,y-s/2);ctx.lineTo(x,y);ctx.lineTo(x,y+s);ctx.lineTo(x+s,y+s/2);ctx.closePath();ctx.fill();
    }
    function drawScene(cv,t,variant){
      if(!cv||!cv.width)return;
      var ctx=cv.getContext("2d"),W=cv.width,H=cv.height;
      ctx.clearRect(0,0,W,H);
      var px=variant==="hero"?mouseX:0,py=variant==="hero"?mouseY:0;
      /* pixel stars, twinkling */
      for(var i=0;i<130;i++){
        var sx=prand(i*3+variant.length)*W,sy=prand(i*7+1)*H*0.72;
        var tw=reduced?0.7:0.35+0.65*Math.abs(Math.sin(t*0.0011+i*1.7));
        ctx.fillStyle=i%9===0?"rgba(0,212,255,"+tw+")":"rgba(190,220,255,"+(tw*0.85)+")";
        var sz=i%11===0?2:1;
        ctx.fillRect(Math.floor(sx-px*3*(i%3)),Math.floor(sy-py*2),sz,sz);
        if(i%23===0){ctx.fillRect(Math.floor(sx)-2,Math.floor(sy),5,1);ctx.fillRect(Math.floor(sx),Math.floor(sy)-2,1,5)}
      }

      /* drifting pixel clouds */
      for(var ci2=0;ci2<7;ci2++){
        var cloudSpeed=reduced?0:t*0.004*(1+ci2%3);
        var clx=((prand(ci2*13+2)*W+cloudSpeed)%(W+90))-45-px*5*(ci2%3+1);
        var cly=H*(0.08+0.09*(ci2%4))-py*3, cs2=3+(ci2%3)*2;
        ctx.fillStyle="rgba(140,190,255,.10)";
        ctx.fillRect(Math.floor(clx),Math.floor(cly),cs2*7,cs2);
        ctx.fillRect(Math.floor(clx+cs2),Math.floor(cly-cs2),cs2*4,cs2);
        ctx.fillRect(Math.floor(clx+cs2*2),Math.floor(cly+cs2),cs2*3,cs2);
      }
      /* shooting stars */
      if(!reduced)for(var si=0;si<3;si++){
        var cyc=((t*0.00012)+si*0.37)%1;
        if(cyc<0.16){
          var sp=cyc/0.16, shx=W*(0.15+0.6*prand(si*7+3))+sp*W*0.22, shy=H*0.06+sp*H*0.2;
          for(var tl=0;tl<9;tl++){
            ctx.fillStyle="rgba(190,240,255,"+(0.9-tl*0.1)+")";
            ctx.fillRect(Math.floor(shx-tl*3),Math.floor(shy-tl*1.6),tl<2?2:1,tl<2?2:1);
          }
        }
      }
      /* blocky pixel moon */
      var narrow=W<230;
      var mxp=W*(narrow?0.90:(variant==="hero"?0.85:0.13))-px*6,
          myp=H*(narrow?0.085:0.24)-py*4,
          mr=narrow?Math.max(7,H*0.045):Math.max(11,H*0.085);
      ctx.fillStyle="rgba(0,212,255,.10)";
      ctx.beginPath();ctx.arc(mxp,myp,mr*1.7,0,6.29);ctx.fill();
      for(var yy=-mr;yy<mr;yy+=2)for(var xx=-mr;xx<mr;xx+=2){
        if(xx*xx+yy*yy<mr*mr){
          var crater=(Math.abs(xx+mr*0.3)<3&&Math.abs(yy-mr*0.2)<3)||(Math.abs(xx-mr*0.35)<2&&Math.abs(yy+mr*0.4)<2);
          ctx.fillStyle=crater?"#9fd8f2":"#dff3ff";
          ctx.fillRect(Math.floor(mxp+xx),Math.floor(myp+yy),2,2);
        }
      }
      /* floating server cubes with parallax + bob */
      var cubes=variant==="hero"
        ?[[.07,.30,13,1],[.16,.58,9,2],[.90,.55,11,1],[.80,.74,8,3],[.05,.78,8,2],[.94,.24,7,3]]
        :[[.08,.34,10,1],[.92,.36,12,2],[.84,.72,8,3],[.16,.74,7,2]];
      cubes.forEach(function(c,ci){
        var bob=reduced?0:Math.sin(t*0.0013+ci*1.9)*4;
        var cx=c[0]*W-px*10*c[3],cy=c[1]*H+bob-py*6*c[3],cs=c[2]*(W<230?0.6:1);
        ctx.fillStyle="rgba(0,212,255,.14)";
        ctx.fillRect(Math.floor(cx-cs*0.7),Math.floor(cy+cs*1.5),Math.floor(cs*1.4),2);
        drawCube(ctx,cx,cy,cs,"#0d2c5e","#1593d8","#082046");
        ctx.fillStyle=(Math.floor(t/600)+ci)%3===0?"#2ee6a8":"#00d4ff";
        ctx.fillRect(Math.floor(cx-cs*0.55),Math.floor(cy+cs*0.15),2,2);
        ctx.fillRect(Math.floor(cx+cs*0.3),Math.floor(cy+cs*0.35),2,2);
      });
      /* stepped pixel mountain layers */
      function ridge(base,amp,seed,color,edge,par){
        ctx.fillStyle=color;
        for(var x=0;x<W;x+=3){
          var n=Math.sin((x+par)*0.016+seed)*0.55+Math.sin((x+par)*0.045+seed*2)*0.3+Math.sin((x+par)*0.11+seed)*0.15;
          var topY=Math.floor((base-Math.abs(n)*amp)/3)*3;
          ctx.fillRect(x,topY,3,H-topY);
          if(edge){ctx.fillStyle=edge;ctx.fillRect(x,topY,3,2);ctx.fillStyle=color}
        }
      }
      ridge(H*0.94,H*0.34,2.1,"rgba(10,26,58,.85)",null,px*14);
      ridge(H*1.0,H*0.24,5.7,"rgba(6,16,38,.95)","rgba(0,212,255,.35)",px*26);

      /* skyline silhouettes with blinking windows */
      for(var bld=0;bld<Math.floor(W/26);bld++){
        var bw=14+Math.floor(prand(bld*3+variant.length)*10), bh2=H*(0.10+prand(bld*7)*0.16);
        var bxx=bld*26-px*8;
        ctx.fillStyle="rgba(7,18,42,.9)";ctx.fillRect(Math.floor(bxx),Math.floor(H-bh2),bw,Math.floor(bh2));
        for(var wy2=H-bh2+5;wy2<H-8;wy2+=7)for(var wx2=bxx+3;wx2<bxx+bw-3;wx2+=6){
          var lit2=prand(bld*31+wx2*3+wy2)>0.45;
          if(lit2){ctx.fillStyle=(Math.floor(t/900)+bld+Math.floor(wx2+wy2))%5===0?"rgba(255,194,77,.25)":"rgba(255,194,77,.85)";
            ctx.fillRect(Math.floor(wx2),Math.floor(wy2),3,3);}
        }
      }
      /* pixel train crossing the zone */
      (function(){
        var trackY=H-38, span=W+340;
        var tx2=reduced?W*0.55:(((t*0.045)%span)-300);
        ctx.fillStyle="rgba(120,170,255,.4)";ctx.fillRect(0,trackY+11,W,2);
        for(var tie=0;tie<W;tie+=12)ctx.fillRect(tie,trackY+13,6,2);
        function car(cx3,w3,color,label){
          ctx.fillStyle=color;ctx.fillRect(Math.floor(cx3),trackY-13,w3,20);
          ctx.fillStyle="rgba(0,212,255,.85)";ctx.fillRect(Math.floor(cx3),trackY-13,w3,3);
          for(var wn=cx3+5;wn<cx3+w3-6;wn+=11){
            ctx.fillStyle=(Math.floor(t/700)+Math.floor(wn))%4===0?"#ffc24d":"#bfe9ff";
            ctx.fillRect(Math.floor(wn),trackY-8,6,6);
          }
          ctx.fillStyle="#eef4ff";ctx.font="7px monospace";ctx.fillText(label,Math.floor(cx3+4),trackY+4);
          ctx.fillStyle="#0a1224";
          [cx3+7,cx3+w3-11].forEach(function(wh){
            ctx.beginPath();ctx.arc(wh,trackY+9,4,0,6.29);ctx.fill();
            ctx.fillStyle="#00d4ff";ctx.fillRect(Math.floor(wh)-1,trackY+8,2,2);ctx.fillStyle="#0a1224";
          });
        }
        car(tx2,86,"#0d2c5e","ZONE-EXPRESS");
        car(tx2+92,64,"#0a2150","vps-01");
        car(tx2+162,64,"#0a2150","vps-02");
        car(tx2+232,64,"#082046","backup");
        /* headlight + smoke pixels */
        ctx.fillStyle="rgba(255,240,190,.20)";
        ctx.beginPath();ctx.moveTo(tx2+86,trackY-6);ctx.lineTo(tx2+150,trackY+2);ctx.lineTo(tx2+150,trackY+12);ctx.closePath();ctx.fill();
        ctx.fillStyle="#ffe9a8";ctx.fillRect(Math.floor(tx2+84),trackY-8,4,4);
        if(!reduced)for(var sm=0;sm<6;sm++){
          var smp=((t*0.0016)+sm*0.17)%1;
          ctx.fillStyle="rgba(180,215,255,"+(0.5-smp*0.45)+")";
          var sms=2+smp*6;
          ctx.fillRect(Math.floor(tx2+66-smp*34),Math.floor(trackY-20-smp*26),sms,sms);
        }
      })();
      /* foreground terrain blocks + blinking node towers */
      ctx.fillStyle="#04101f";
      for(var bx=0;bx<W;bx+=6){
        var bh=6+Math.floor(prand(bx*1.3+variant.length)*3)*3;
        ctx.fillRect(bx,H-bh,6,bh);
        ctx.fillStyle="rgba(46,230,168,.5)";ctx.fillRect(bx,H-bh,6,2);ctx.fillStyle="#04101f";
      }
      [0.06,0.93].forEach(function(fx,ti){
        var tx=Math.floor(W*fx),th=Math.floor(H*0.20);
        ctx.fillStyle="#0a1e40";ctx.fillRect(tx,H-th,7,th);
        for(var wy=H-th+4;wy<H-6;wy+=6){
          ctx.fillStyle=(Math.floor(t/500)+wy+ti)%4===0?"#ffc24d":"rgba(0,212,255,.75)";
          ctx.fillRect(tx+2,wy,3,3);
        }
        ctx.fillStyle=(Math.floor(t/700)+ti)%2===0?"#ff6b7a":"rgba(255,107,122,.25)";
        ctx.fillRect(tx+2,H-th-4,3,3);
      });
    }
    function sizeScenes(){fitCanvas(heroCanvas);fitCanvas(ctaCanvas);
      drawScene(heroCanvas,1200,"hero");drawScene(ctaCanvas,1200,"cta")}
    sizeScenes();
    window.addEventListener("resize",sizeScenes);
    heroCanvas.parentElement.addEventListener("pointermove",function(e){
      var r=heroCanvas.getBoundingClientRect();
      mouseX=((e.clientX-r.left)/r.width-0.5)*2;
      mouseY=((e.clientY-r.top)/r.height-0.5)*2;
    });
    heroCanvas.parentElement.addEventListener("pointerleave",function(){mouseX=0;mouseY=0});
    if("IntersectionObserver" in window){
      var sceneIO=new IntersectionObserver(function(es){
        es.forEach(function(en){
          if(en.target===heroCanvas)heroVisible=en.isIntersecting;
          if(en.target===ctaCanvas)ctaVisible=en.isIntersecting;
        });
      },{threshold:0.02});
      sceneIO.observe(heroCanvas);sceneIO.observe(ctaCanvas);
    }else{ctaVisible=true}
    if(!reduced){
      (function sceneLoop(t){
        if(heroVisible)drawScene(heroCanvas,t||0,"hero");
        if(ctaVisible)drawScene(ctaCanvas,t||0,"cta");
        requestAnimationFrame(sceneLoop);
      })(0);
    }

    /* ================= ASCII animation panels ================= */
    function grid(c,r){var g=[];for(var y=0;y<r;y++){var row=[];for(var x=0;x<c;x++)row.push(" ");g.push(row)}return g}
    function put(g,x,y,str){for(var i=0;i<str.length;i++){var xx=x+i;if(g[y]&&xx>=0&&xx<g[y].length)g[y][xx]=str[i]}}
    function gstr(g){return g.map(function(r){return r.join("")}).join("\n")}
    var asciiGen={
    cubes:function(t){
      var g=grid(34,8);
      for(var i=0;i<3;i++){
        var x=1+i*11,y=1+((t+i*2)%4<2?0:1);
        put(g,x+2,y,"+-------+");put(g,x+1,y+1,"/       /|");
        put(g,x,y+2,"+-------+ |");put(g,x,y+3,"|       | +");
        put(g,x,y+4,"|       |/");put(g,x,y+5,"+-------+");
        var lit=(t+i*3)%6;
        put(g,x+2,y+3,lit<3?"▓▓▓":"░░░");
        put(g,x+2,y+4,lit>=3?"▓▓▓":"░░░");
        put(g,x+3,y+6,i===1?"vps-02":"app-0"+(i+1));
      }
      return gstr(g);
    },
    terminal:function(t){
      var lines=["$ zone deploy wordpress","  pulling wordpress:latest ... ok",
        "  creating container ... ok","  attaching domain + SSL ... ok",
        "  [✓] wordpress-01 is live","","$ "];
      var total=lines.join("").length+14,shown=t%(total+30),out=[],acc=0;
      for(var i=0;i<lines.length;i++){
        if(shown<=acc)break;
        out.push(lines[i].slice(0,shown-acc));acc+=lines[i].length;
      }
      if(out.length)out[out.length-1]+=(t%8<4?"▌":" ");
      while(out.length<7)out.push("");
      return out.join("\n");
    },
    logs:function(t){
      var msgs=["ok   GET / 200 · 84ms","info autosave done in 1.9s",
        "ok   PHP-FPM workers healthy","warn slow query: wp_options",
        "ok   backup snapshot queued","info cache hit ratio 94%",
        "ok   agent heartbeat 42ms","info n8n workflow finished",
        "ok   update check: clean","info network in 3.2 Mb/s",
        "ok   world saved · 1.8 GB","info restart window: 04:00"];
      var out=[];
      for(var i=0;i<7;i++){
        var idx=(Math.floor(t/2)+i)%msgs.length,sec=(31+idx*7)%60;
        out.push("[12:04:"+("0"+sec).slice(-2)+"] "+msgs[idx]);
      }
      return out.join("\n");
    },
    backup:function(t){
      var g=grid(34,8),spin="|/-\\"[t%4];
      put(g,0,0,"snapshot wordpress-01  "+spin);
      var rows=[["files  ",0],["uploads",14],["config ",28],["db     ",42]];
      rows.forEach(function(r,i){
        var pct=Math.min(100,((t*3+r[1])%118));
        var filled=Math.round(pct/100*16),bar="";
        for(var b=0;b<16;b++)bar+=b<filled?"█":"░";
        put(g,0,2+i,r[0]+" ["+bar+"] "+pct+"%");
      });
      put(g,0,7,((t*3)%118)>=100?"[✓] encrypted · restore point set":"encrypting before upload ...");
      return gstr(g);
    },
    flap:function(t){
      var cycle=t%56,seed=Math.floor(t/56),g=grid(34,8),code="";
      for(var i=0;i<6;i++){
        var d=cycle<30?Math.floor(prand(t*7+i*13)*10):Math.floor(prand(seed*31+i*7)*10);
        code+="["+d+"] ";
      }
      put(g,4,1,cycle<30?"· · · · · · · · · · ·":"");
      put(g,4,2,code.trim());
      put(g,4,3,cycle<30?"· · · · · · · · · · ·":"");
      var left=Math.max(0,30-Math.floor(cycle/2)),bar="";
      for(var b=0;b<22;b++)bar+=b<left*22/30?"█":"░";
      put(g,3,5,"refresh ["+bar+"]");
      put(g,3,6,cycle<30?"flipping to next code ...":"code valid · single use");
      return gstr(g);
    },
    matrix:function(t){
      var g=grid(34,8),chars="01<>[]{}#$%&*+=/\\|ZONE";
      for(var x=0;x<34;x++){
        var speed=1+(x%3),head=Math.floor(t*speed/2+x*3)%14-3;
        for(var y=0;y<8;y++){
          var d=head-y;
          if(d===0)g[y][x]=chars[Math.floor(prand(x*17+t)*chars.length)];
          else if(d>0&&d<5)g[y][x]=chars[Math.floor(prand(x*31+y*7+Math.floor(t/3))*chars.length)];
        }
      }
      return gstr(g);
    },
    maze:function(t){
      var g=grid(34,8),x,y;
      for(x=0;x<34;x++){g[0][x]="─";g[7][x]="─"}
      for(y=0;y<8;y++){g[y][0]="│";g[y][33]="│"}
      g[0][0]="┌";g[0][33]="┐";g[7][0]="└";g[7][33]="┘";
      [[8,1,5],[16,2,6],[24,1,4]].forEach(function(w){for(y=w[1];y<=w[2];y++)g[y][w[0]]="│"});
      [[2,10,3],[12,22,5],[20,31,2],[4,14,6]].forEach(function(w){for(x=w[0];x<=w[1];x++)g[w[2]][x]="─"});
      var path=[[1,1],[6,1],[6,2],[10,2],[10,4],[14,4],[14,6],[20,6],[20,4],[22,4],[22,1],[28,1],[28,3],[31,3],[31,6]];
      var pts=[];
      for(var i=0;i<path.length-1;i++){
        var a=path[i],b=path[i+1],steps=Math.max(Math.abs(b[0]-a[0]),Math.abs(b[1]-a[1]));
        for(var s2=0;s2<steps;s2++)pts.push([Math.round(a[0]+(b[0]-a[0])*s2/steps),Math.round(a[1]+(b[1]-a[1])*s2/steps)]);
      }
      pts.push(path[path.length-1]);
      var pos=t%(pts.length+16);
      pts.forEach(function(p2,i2){if(i2<pos&&g[p2[1]])g[p2[1]][p2[0]]="·"});
      var cur=pts[Math.min(pos,pts.length-1)];
      g[cur[1]][cur[0]]="@";g[6][31]="⚑";
      return gstr(g);
    },
    life:function(t,st){
      if(!st.cells||t%110===0){
        st.cells=grid(34,8).map(function(r){return r.map(function(){return 0})});
        [[2,1],[3,2],[1,3],[2,3],[3,3],[12,2],[13,2],[14,2],[20,1],[21,1],[20,2],[21,2],
         [27,4],[28,5],[26,6],[27,6],[28,6],[16,5],[17,5],[18,5]].forEach(function(c){st.cells[c[1]][c[0]]=1});
        for(var i=0;i<26;i++)st.cells[Math.floor(prand(i*3+t)*8)][Math.floor(prand(i*7+t)*34)]=1;
      }else if(t%2===0){
        var old=st.cells,next=old.map(function(r){return r.slice()});
        for(var y=0;y<8;y++)for(var x=0;x<34;x++){
          var n=0;
          for(var dy=-1;dy<=1;dy++)for(var dx=-1;dx<=1;dx++){
            if(!dx&&!dy)continue;
            n+=old[(y+dy+8)%8][(x+dx+34)%34];
          }
          next[y][x]=old[y][x]?(n===2||n===3?1:0):(n===3?1:0);
        }
        st.cells=next;
      }
      return st.cells.map(function(r){return r.map(function(c){return c?"▓":"·"}).join("")}).join("\n");
    },
    helix:function(t){
      var g=grid(34,8);
      for(var x=0;x<32;x+=2){
        var ph=x*0.42+t*0.35;
        var y1=Math.round(3+2.6*Math.sin(ph)),y2=Math.round(3-2.6*Math.sin(ph));
        if(x%6===0)for(var y=Math.min(y1,y2);y<=Math.max(y1,y2);y++)g[y][x]="┊";
        g[y1][x]="●";g[y2][x]="○";
      }
      var hex="0123456789abcdef",hash="";
      for(var i=0;i<12;i++)hash+=hex[Math.floor(prand(Math.floor(t/4)*13+i*7)*16)];
      put(g,0,7,"aes-256 · sha256:"+hash+"…");
      return gstr(g);
    },
    radar:function(t){
      var g=grid(34,8),cx=16.5,cy=3.5,sweep=t*0.22;
      for(var y=0;y<8;y++)for(var x=0;x<34;x++){
        var dx=(x-cx)/16,dy=(y-cy)/3.5,d=dx*dx+dy*dy;
        if(d>1)continue;
        if(d>0.82){g[y][x]="○";continue}
        var ang=Math.atan2(dy,dx),diff=((sweep-ang)%6.283+6.283)%6.283;
        if(diff<0.35)g[y][x]="+";else if(diff<1.4)g[y][x]="·";
      }
      [[9,2],[23,5],[19,1],[13,6]].forEach(function(b,i){
        if((t+i*9)%36<20)g[b[1]][b[0]]="▓";
      });
      g[3][16]="+";g[4][17]="+";
      return gstr(g);
    },

    barchart:function(t){
      var g=grid(34,8),labels=["api","web","app","n8n","db","cache"];
      for(var i=0;i<6;i++){
        var h=1+Math.round(2.5+2.5*Math.sin(t*0.22+i*1.3));
        for(var y=0;y<h;y++)put(g,2+i*5,5-y,"▓▓▓");
        put(g,2+i*5,6,labels[i]);
      }
      put(g,0,6,"└───────────────────────────────");
      put(g,0,0,"rollout · apps updated");
      return gstr(g);
    },
    meters:function(t){
      var rows=[["CPU ",0],["RAM ",40],["DISK",70],["NET ",25]],out=[];
      rows.forEach(function(r){
        var pct=Math.round(50+42*Math.sin(t*0.18+r[1]));
        var filled=Math.round(pct/100*20),bar="";
        for(var b=0;b<20;b++)bar+=b<filled?"█":"░";
        out.push(r[0]+" ["+bar+"] "+pct+"%");
      });
      out.unshift("vps dhaka-01 · live meters","","");
      out.push("limits enforced per container");
      return out.join("\n");
    },
    gauge:function(t){
      var g=grid(34,8),cx=16,cy=4,pct=Math.round(50+45*Math.sin(t*0.16));
      for(var y=0;y<8;y++)for(var x=0;x<34;x++){
        var dx=(x-cx)/13,dy=(y-cy)/3.4,d=dx*dx+dy*dy;
        if(d>0.72&&d<1.05&&y<=cy+1){
          var ang=Math.atan2(-dy,dx),frac=(Math.PI-ang)/Math.PI;
          g[y][x]=frac*100<=pct?"▓":"░";
        }
      }
      var na=Math.PI-(pct/100)*Math.PI;
      for(var s2=1;s2<9;s2++){
        var nx=Math.round(cx+Math.cos(na)*s2*1.35),ny=Math.round(cy-Math.sin(na)*s2*0.36);
        if(g[ny]&&g[ny][nx]!==undefined)g[ny][nx]="*";
      }
      put(g,cx-3,cy+2,pct+"% ok");
      put(g,2,7,"health");put(g,26,7,"alerts");
      return gstr(g);
    },
    hourglass:function(t){
      var g=grid(34,8),cycle=(t%70)/70;
      put(g,11,0,"+-----------+");put(g,11,7,"+-----------+");
      for(var y=1;y<7;y++){
        var inset=y<4?y-1:6-y;
        g[y][12+inset]="\\";g[y][21-inset]="/";
        if(y>=4)g[y][12+inset]="/",g[y][21-inset]="\\";
      }
      var topRows=Math.round((1-cycle)*3),botRows=Math.round(cycle*3),i;
      for(i=0;i<topRows;i++)put(g,14+i,1+i,"·····".slice(0,7-i*2));
      for(i=0;i<botRows;i++)put(g,15-i,6-i,"▓▓▓".slice(0,3+i*2));
      if(cycle>0.02&&cycle<0.98)g[3+(t%2)][16]=":";
      put(g,1,3,"provision");put(g,24,3,Math.round(cycle*100)+"%");
      return gstr(g);
    },
    tree:function(t){
      var g=grid(34,8),depth=1+Math.floor((t%60)/12);
      function branch(x,y,len,ang,d){
        if(d>depth||len<1)return;
        var x2=Math.round(x+Math.cos(ang)*len*1.7),y2=Math.round(y-Math.sin(ang)*len*0.62);
        var steps=Math.max(Math.abs(x2-x),Math.abs(y2-y),1);
        for(var i=0;i<=steps;i++){
          var px2=Math.round(x+(x2-x)*i/steps),py2=Math.round(y+(y2-y)*i/steps);
          if(g[py2]&&g[py2][px2]!==undefined)g[py2][px2]=d===depth?"*":"|";
        }
        branch(x2,y2,len*0.72,ang+0.55,d+1);
        branch(x2,y2,len*0.72,ang-0.55,d+1);
      }
      branch(16,7,4.6,Math.PI/2,1);
      put(g,1,7,"zone/");put(g,24,7,"growing");
      return gstr(g);
    },
    solar:function(t){
      var g=grid(34,8),cx=16,cy=3;
      [[6,1.6],[11,2.6],[15,3.4]].forEach(function(o,oi){
        for(var a=0;a<6.29;a+=0.14){
          var x=Math.round(cx+Math.cos(a)*o[0]),y=Math.round(cy+Math.sin(a)*o[1]);
          if(g[y]&&g[y][x]===" ")g[y][x]="·";
        }
        var pa=t*(0.10-oi*0.025)+oi*2.1;
        var px2=Math.round(cx+Math.cos(pa)*o[0]),py2=Math.round(cy+Math.sin(pa)*o[1]);
        if(g[py2])g[py2][px2]=oi===1?"◎":"●";
      });
      put(g,cx-1,cy,"☀");
      put(g,1,7,"vps in orbit");put(g,25,7,"panel");
      return gstr(g);
    },
    static:function(t){
      var g=grid(34,8),chars=" .:-=+*#%@";
      for(var y=0;y<8;y++)for(var x=0;x<34;x++)
        g[y][x]=chars[Math.floor(prand(x*13+y*29+t*7)*chars.length)];
      if(t%44<16)put(g,6,3,"[ rollback ready ]");
      return gstr(g);
    },
    cradle:function(t){
      var g=grid(34,8),swing=Math.sin(t*0.24);
      put(g,4,0,"──────────────────────────");
      for(var i=0;i<5;i++){
        var bx=9+i*4,off=0;
        if(i===0)off=Math.min(0,swing)*5;
        if(i===4)off=Math.max(0,swing)*5;
        var ballX=Math.round(bx+off),ballY=5-Math.round(Math.abs(off)*0.45);
        for(var y=1;y<ballY;y++){
          var lx=Math.round(bx+(ballX-bx)*(y/ballY));
          if(g[y])g[y][lx]="|";
        }
        if(g[ballY]){g[ballY][ballX-1]="(";g[ballY][ballX]="●";g[ballY][ballX+1]=")"}
      }
      put(g,8,7,"restart · restart · restart");
      return gstr(g);
    },
    departure:function(t){
      var rows=[["v1.4.2","DONE  "],["v1.5.0","ROLLING"],["v1.5.1","QUEUED"],["v1.6.0","PLANNED"]];
      var out=["VER     STATUS      GATE"];
      rows.forEach(function(r,i){
        var flip=(t+i*9)%36<7;
        var status=flip?r[1].split("").map(function(c){return c===" "?" ":String.fromCharCode(65+Math.floor(prand(t*3+i)*26))}).join(""):r[1];
        out.push(r[0]+"  "+status+"  zone-"+(i+1));
      });
      out.push("","rollback gate always open");
      return out.join("\n");
    },
    glider:function(t){
      var g=grid(34,8);
      put(g,1,2,"▓▓");put(g,1,3,"▓▓");
      put(g,6,1,"·▓·");put(g,6,2,"▓▓▓");put(g,6,3,"▓··▓");
      put(g,14,2,"▓▓");put(g,14,3,"▓▓");
      for(var k=0;k<3;k++){
        var gx=17+((t+k*11)%15),gy=1+((t+k*11)%5);
        if(gy<6){put(g,gx,gy,"·▓·");put(g,gx,gy+1,"··▓");put(g,gx,gy+2,"▓▓▓")}
      }
      put(g,1,7,"new containers glide in →");
      return gstr(g);
    },
    waveform:function(t){
      var g=grid(34,8);
      for(var x=0;x<34;x++){
        var v=Math.sin(x*0.42+t*0.3)*2.2+Math.sin(x*0.13-t*0.17)*1.1;
        var y=Math.max(0,Math.min(6,Math.round(3-v)));
        g[y][x]="▓";
        if(y<6)g[y+1][x]="░";
      }
      put(g,0,7,"traffic drained · refilled · smooth");
      return gstr(g);
    },
    install:function(t){
      var lines=["$ curl -sSL zone.omeluvo.online/install-agent.sh | bash","  checking VPS ... ok",
        "  installing agent ... ok","  registering with panel ... ok",
        "  docker ready ... ok","  [✓] your VPS is in the zone","","$ "];
      var total=lines.join("").length+12,shown=t%(total+26),out=[],acc=0;
      for(var i=0;i<lines.length;i++){
        if(shown<=acc)break;
        out.push(lines[i].slice(0,shown-acc));acc+=lines[i].length;
      }
      if(out.length)out[out.length-1]+=(t%8<4?"▌":" ");
      while(out.length<7)out.push("");
      return out.join("\n");
    },
    worldmap:function(t){
      var W=72,H=13,g=grid(W,H);
      var land=[[[4,15],[31,67]],[[2,18],[28,70]],[[3,17],[28,35],[37,69]],
        [[5,16],[29,37],[39,67]],[[7,15],[30,39],[41,65]],[[9,14],[31,40],[43,62]],
        [[11,18],[32,39],[54,63]],[[12,19],[33,38],[56,64]],[[13,18],[34,37],[58,68]],
        [[14,17],[60,67]],[[14,16],[61,66]],[[15,16]],[]];
      land.forEach(function(segs,y){
        segs.forEach(function(sg){for(var x=sg[0];x<=sg[1];x++)g[y][x]="░"});
      });
      for(var y=0;y<H;y++)for(var x=0;x<W;x++)if(g[y][x]===" "&&(x+y*3)%7===0)g[y][x]="·";
      var nodes=[[10,4],[16,8],[32,3],[47,5],[55,7],[63,4],[65,9]];
      var arcs=[[0,2],[2,3],[3,4],[3,5],[4,6],[0,1]];
      arcs.forEach(function(a,ai){
        var A=nodes[a[0]],B=nodes[a[1]];
        for(var i=0;i<=24;i++){
          var f=i/24,x=Math.round(A[0]+(B[0]-A[0])*f);
          var y=Math.round(A[1]+(B[1]-A[1])*f-Math.sin(f*Math.PI)*2.2);
          if(g[y]&&g[y][x]!==undefined&&g[y][x]!=="+")g[y][x]="·";
        }
        var pf=((t*0.02)+ai*0.23)%1;
        var px2=Math.round(A[0]+(B[0]-A[0])*pf);
        var py2=Math.round(A[1]+(B[1]-A[1])*pf-Math.sin(pf*Math.PI)*2.2);
        if(g[py2])g[py2][px2]="*";
      });
      nodes.forEach(function(n,i){
        g[n[1]][n[0]]=(t+i*6)%24<14?"+":"◎";
      });
      put(g,42,11,"dhaka-01");
      return gstr(g);
    },
    globe:function(t){
      var g=grid(64,11),cx=31.5,cy=5;
      for(var y=0;y<11;y++)for(var x=0;x<64;x++){
        var dx=(x-cx)/30,dy=(y-cy)/5,d=dx*dx+dy*dy;
        if(d>1)continue;
        if(d>0.9){g[y][x]="○";continue}
        var v=Math.sin(x*0.32+t*0.14)+Math.cos(y*1.15)+Math.sin((x+y*2)*0.17-t*0.07);
        g[y][x]=v>1.25?"▓":v>0.75?"░":"·";
      }
      [[18,3],[33,2],[45,5],[27,7],[50,3]].forEach(function(p2,i){
        if((t+i*7)%30<18)g[p2[1]][p2[0]]="+";
      });
      return gstr(g);
    }
    };
    var asciiEls=$$("[data-ascii]");
    asciiEls.forEach(function(el,i){
      el._pre=el.querySelector("pre");el._state={};el._tick=i*17;el._visible=false;
      el._render=function(){
        el._pre.textContent=asciiGen[el.dataset.ascii](el._tick,el._state);
      };
      el._tick+=26;el._render(); /* initial frame so panels are never blank */
    });
    if(reduced){
      asciiEls.forEach(function(el){el._tick+=26;el._render()});
    }else{
      if("IntersectionObserver" in window){
        var asciiIO=new IntersectionObserver(function(es){
          es.forEach(function(en){en.target._visible=en.isIntersecting;
            if(en.isIntersecting)en.target._render()});
        },{threshold:0.12});
        asciiEls.forEach(function(el){asciiIO.observe(el)});
      }else asciiEls.forEach(function(el){el._visible=true});
      var lastAscii=0;
      (function asciiLoop(now){
        if(now-lastAscii>115){
          lastAscii=now;
          asciiEls.forEach(function(el){if(el._visible){el._tick++;el._render()}});
        }
        requestAnimationFrame(asciiLoop);
      })(0);
    }

    /* ---------- panel data ---------- */
    var servers=[
     {id:"wordpress-01",kind:"WordPress · MySQL",ico:"W",on:true,cpu:34,ram:58,disk:41,net:22,
      log:[["ok","Container started · domain attached"],["","HTTPS certificate valid · auto-renew on"],["ok","GET / 200 · 84ms"],["","Backup snapshot completed in 1.9s"],["warn","Slow query on wp_options — consider cache"]]},
     {id:"n8n-flow",kind:"n8n · automation",ico:"N",on:true,cpu:47,ram:66,disk:55,net:38,
      log:[["ok","n8n editor online"],["","23 workflows active"],["ok","Webhook executions: 1,204 today"],["","Queue healthy · 0 failed"]]},
     {id:"nextcloud",kind:"Nextcloud · PostgreSQL",ico:"C",on:true,cpu:9,ram:18,disk:12,net:14,
      log:[["ok","Nextcloud online"],["","Files synced for 4 users"],["ok","Cron jobs running on schedule"]]},
     {id:"portfolio-web",kind:"Website · NGINX",ico:"S",on:false,cpu:0,ram:0,disk:23,net:0,
      log:[["warn","Container stopped by owner"],["","Last backup: yesterday 03:00"]]}
    ];
    var selected=servers[0];

    var serverList=$("#serverList"),consoleBox=$("#consoleBox"),consoleTitle=$("#consoleTitle");
    function stamp(){var d=new Date();return ("0"+d.getHours()).slice(-2)+":"+("0"+d.getMinutes()).slice(-2)+":"+("0"+d.getSeconds()).slice(-2)}
    function logLine(cls,text){
      var div=document.createElement("div");
      div.innerHTML='<span class="t">['+stamp()+']</span> <span class="'+cls+'"></span>';
      div.querySelector("span:last-child").textContent=text;
      consoleBox.appendChild(div);consoleBox.scrollTop=consoleBox.scrollHeight;
    }
    function renderServers(){
      serverList.innerHTML="";
      servers.forEach(function(s){
        var b=document.createElement("button");
        b.type="button";b.className="server-row"+(s===selected?" selected":"");
        b.setAttribute("aria-pressed",s===selected?"true":"false");
        b.innerHTML='<span class="s-ico">'+s.ico+'</span><span class="s-meta"><b></b><small></small></span>'+
          '<span class="status '+(s.on?"on":"off")+'"><span class="dot"></span>'+(s.on?"Online":"Stopped")+"</span>";
        b.querySelector("b").textContent=s.id;
        b.querySelector("small").textContent=s.kind;
        b.addEventListener("click",function(){selectServer(s)});
        serverList.appendChild(b);
      });
      var running=servers.filter(function(s){return s.on}).length;
      $("#runningCount").textContent=running+" of "+servers.length;
    }
    function selectServer(s){
      selected=s;renderServers();renderGauges();
      consoleTitle.textContent=s.id+" · console";
      consoleBox.innerHTML="";
      logLine("cmd","— attached to "+s.id+" ("+s.kind+") —");
      s.log.forEach(function(l){logLine(l[0],l[1])});
      if(!s.on)logLine("warn","App is stopped. Press Start to boot it.");
    }
    renderServers();selectServer(selected);

    /* console commands */
    $("#consoleForm").addEventListener("submit",function(e){
      e.preventDefault();
      var input=$("#consoleInput"),cmd=input.value.trim();
      if(!cmd)return;input.value="";
      logLine("cmd","> "+cmd);
      var c=cmd.toLowerCase();
      setTimeout(function(){
        if(c==="help")logLine("","Commands: status · uptime · save · clear");
        else if(c==="status")logLine(selected.on?"ok":"warn",selected.id+" is "+(selected.on?"online — CPU "+selected.cpu+"%, RAM "+selected.ram+"%":"stopped"));
            else if(c==="uptime")logLine("","Uptime: 6d 14h 22m · restarts this week: 1");
        else if(c==="save"){logLine("","Taking snapshot…");setTimeout(function(){logLine("ok","Save complete. Backup snapshot queued.")},650)}
        else if(c==="clear")consoleBox.innerHTML="";
        else logLine("warn","Unknown command '"+cmd+"'. Try: help");
      },260);
    });
    function power(action){
      if(action==="start"){
        if(selected.on){logLine("warn",selected.id+" is already running.");return}
        selected.on=true;if(!selected.cpu){selected.cpu=18;selected.ram=32;selected.net=11}
        logLine("","Booting container "+selected.id+"…");
        setTimeout(function(){logLine("ok",selected.id+" is online. Welcome back to the zone.")},700);
      }else if(action==="stop"){
        if(!selected.on){logLine("warn",selected.id+" is already stopped.");return}
        selected.on=false;selected.cpu=0;selected.ram=0;selected.net=0;
        logLine("warn","Stopping "+selected.id+" gracefully…");
        setTimeout(function(){logLine("","Container stopped. Data volume kept safe.")},600);
      }else{
        logLine("","Restarting "+selected.id+"…");
        setTimeout(function(){selected.on=true;if(!selected.cpu){selected.cpu=24;selected.ram=40;selected.net=16}logLine("ok",selected.id+" restarted and healthy.");renderServers();renderGauges()},900);
      }
      renderServers();renderGauges();
    }
    $("#btnStart").addEventListener("click",function(){power("start")});
    $("#btnStop").addEventListener("click",function(){power("stop")});
    $("#btnRestart").addEventListener("click",function(){power("restart")});

    /* gauges */
    function renderGauges(){
      var s=selected;
      var data=[
        {label:"CPU",val:s.cpu,unit:"%",note:s.id+" · container limit 2 vCPU"},
        {label:"Memory",val:s.ram,unit:"%",note:s.id+" · container limit 4 GB"},
        {label:"Disk",val:s.disk,unit:"%",note:"App files, volumes & backups"},
        {label:"Network",val:s.net,unit:"%",note:"Live traffic through the VPS"}
      ];
      var box=$("#gauges");box.innerHTML="";
      data.forEach(function(g){
        var d=document.createElement("div");d.className="gauge";
        d.innerHTML="<small>"+g.label+"</small><div class='val'><span class='num'>0</span><span>"+g.unit+"</span></div>"+
          "<div class='bar'><i></i></div><p></p>";
        d.querySelector("p").textContent=g.note;
        box.appendChild(d);

        var numEl=d.querySelector(".num");
        if(reduced){numEl.textContent=g.val}
        else{var start=null;var target=g.val;
          (function countUp(ts){if(!start)start=ts;var f=Math.min(1,(ts-start)/900);
            numEl.textContent=Math.round(target*(1-Math.pow(1-f,3)));
            if(f<1)requestAnimationFrame(countUp)})(performance.now());
        }
        requestAnimationFrame(function(){requestAnimationFrame(function(){d.querySelector(".bar i").style.width=g.val+"%"})});
      });
    }
    renderGauges();

    /* files */
    var files=[
     ["▦","wp-content/","Themes, plugins & uploads","1.8 GB"],["▦","uploads/","Media library","412 MB"],
     ["▤","themes/","3 installed themes","96 MB"],["≡","wp-config.php","WordPress configuration","4 KB"],
     ["≡",".env","App environment variables","9 KB"],["↺","backups/","7 snapshots, latest today","3.1 GB"]
    ];
    var fileList=$("#fileList");
    files.forEach(function(f){
      var row=document.createElement("div");row.className="file-row";
      row.innerHTML='<span class="f-ico">'+f[0]+'</span><span><b></b><small></small></span><span class="f-size">'+f[3]+"</span>";
      row.querySelector("b").textContent=f[1];row.querySelector("small").textContent=f[2];
      fileList.appendChild(row);
    });

    /* templates */
    var templates=[
     {name:"WordPress",cat:"web",ico:"W",desc:"WordPress + MySQL stack with generated passwords, domain and auto-HTTPS."},
     {name:"Ghost",cat:"web",ico:"G",desc:"Ghost publishing platform with MySQL, ready for your domain."},
     {name:"n8n",cat:"auto",ico:"N",desc:"Workflow automation with webhooks, schedules and 400+ integrations."},
     {name:"Uptime Kuma",cat:"auto",ico:"U",desc:"Uptime monitoring and status pages for everything you run."},
     {name:"Nextcloud",cat:"apps",ico:"C",desc:"Your own cloud files, calendar and contacts on your VPS."},
     {name:"Node.js App",cat:"apps",ico:"J",desc:"Deploy from a Git repo or Docker image with env vars and logs."},
     {name:"Static Website",cat:"web",ico:"S",desc:"NGINX-served site with HTTPS, custom domains and instant rollbacks."},
     {name:"PostgreSQL",cat:"data",ico:"P",desc:"Private-by-default PostgreSQL with dumps included in backups."}
    ];
    var catLabel={web:"Website",auto:"Automation",apps:"Application",data:"Database"};

    var coverArt={
     web:"  ▓▓        ☁\n ▓▓▓▓   ⚑\n▓▓▓▓▓▓ ▓▓▓\n░░▓▓░░░░░░\n▓▓░░▓▓▓░░▓",
     auto:" ┌─────────┐\n │ /start  │\n └─────────┘\n   ┌───────┐\n   │ ● ● ● │",
     apps:" ┌───────────┐\n │ ● ● ●     │\n │ > npm run │\n │   build ✓ │\n └───────────┘",
     data:"   ╭─────╮\n  │ ▓▓▓▓▓ │\n  │ ░░░░░ │\n  │ ▓▓▓▓▓ │\n   ╰─────╯"
    };
    var tplGrid=$("#tplGrid"),miniTpl=$("#miniTpl");
    templates.forEach(function(t,i){
      var card=document.createElement("article");
      card.className="tpl";card.dataset.cat=t.cat;
      card.innerHTML='<div class="tpl-cover" aria-hidden="true"><pre>'+coverArt[t.cat]+'</pre></div><div class="tpl-top"><span class="s-ico">'+t.ico+'</span><span><span class="cat">'+catLabel[t.cat]+'</span><h3></h3></span></div><p></p>'+
        '<button class="deploy" type="button">Deploy template</button>';
      card.querySelector("h3").textContent=t.name;
      card.querySelector("p").textContent=t.desc;
      var btn=card.querySelector(".deploy");
      btn.addEventListener("click",function(){
        btn.textContent="Queued in your zone ✓";btn.classList.add("done");
        setTimeout(function(){btn.textContent="Deploy template";btn.classList.remove("done")},2400);
      });
      if(tplGrid)tplGrid.appendChild(card);
      if(i<6){
        var mini=document.createElement("div");mini.className="mini";
        mini.innerHTML='<span class="s-ico">'+t.ico+"</span><b></b><p></p>";
        mini.querySelector("b").textContent=t.name;
        mini.querySelector("p").textContent=t.desc;
        miniTpl.appendChild(mini);
      }
    });
    $$(".filter").forEach(function(f){
      f.addEventListener("click",function(){
        $$(".filter").forEach(function(x){x.setAttribute("aria-pressed","false")});
        f.setAttribute("aria-pressed","true");
        var want=f.dataset.filter;
        $$(".tpl",tplGrid).forEach(function(card){
          card.classList.toggle("hidden",want!=="all"&&card.dataset.cat!==want);
        });
      });
    });

    /* tabs */
    var crumbNames={"pane-console":"Live Console","pane-perf":"Performance","pane-files":"File Manager","pane-tpl":"Templates"};
    $$(".tab").forEach(function(tab){
      tab.addEventListener("click",function(){
        $$(".tab").forEach(function(t){t.setAttribute("aria-selected","false")});
        tab.setAttribute("aria-selected","true");
        $$(".pane").forEach(function(p){p.classList.toggle("active",p.id===tab.dataset.pane)});
        $("#crumbView").textContent=crumbNames[tab.dataset.pane];
        if(tab.dataset.pane==="pane-perf")renderGauges();
      });
    });

    /* faq */
    var faqs=[
     ["What is Omeluvo Zone?","Omeluvo Zone is a control panel for the VPS you already own. Connect your server with one command, then run WordPress, n8n, Nextcloud, websites and databases side by side — each app in its own isolated container, managed from one dark, fast dashboard."],
     ["Do you sell hosting?","No — bring your own VPS from any provider. You keep full control of the server and pay your provider directly; Omeluvo Zone gives you the panel, agent, one-click apps, monitoring and backups. Free for 1 VPS, paid plans add more."],
     ["Which operating systems are supported?","Ubuntu 22.04/24.04, Debian 12 and the RHEL family 9 (RHEL, Rocky, AlmaLinux). The agent installs Docker for you and connects outbound only — no inbound panel port, and your root password is never stored."],
     ["Is each app really isolated?","Yes. Every app runs in its own container with separate CPU, memory and disk limits, its own network and its own files. Databases stay private by default — ports open only if you ask."],
     ["Can my team help manage a VPS?","Yes. Invite teammates with viewer, member or admin roles, scoped per account. Billing stays owner-only, and every action lands in the audit log."],
     ["What about backups and payments?","Snapshots run on a schedule or on demand, include database dumps, and restore in a couple of clicks. Pay with bKash/Nagad in BDT or card in USD — draft pricing: Free, Pro ৳599/$4.99, Team ৳1,499/$12.99 per month."]
    ];
    var faqList=$("#faqList"); if(faqList){
    faqs.forEach(function(f,i){
      var item=document.createElement("div");item.className="faq"+(i===0?" open":"");
      var btn=document.createElement("button");btn.type="button";
      btn.setAttribute("aria-expanded",i===0?"true":"false");
      btn.innerHTML="<span></span><span class='plus' aria-hidden='true'>+</span>";
      btn.querySelector("span").textContent=f[0];
      var ans=document.createElement("div");ans.className="answer";ans.innerHTML=f[1];
      btn.addEventListener("click",function(){
        var open=item.classList.toggle("open");
        btn.setAttribute("aria-expanded",open?"true":"false");
      });
      item.appendChild(btn);item.appendChild(ans);faqList.appendChild(item);
    }); }

    /* scroll-triggered reveals */
    var revealEls=$$(".sec-head,.arow,.tpl,.net-stat,.faq,.cta-box,.subhead,.world-banner,.globe-banner");
    if(reduced||!("IntersectionObserver" in window)){
      revealEls.forEach(function(el){el.classList.add("in")});
    }else{
      revealEls.forEach(function(el,i){el.classList.add("reveal")});
      var revIO=new IntersectionObserver(function(es){
        es.forEach(function(en){
          if(en.isIntersecting){en.target.classList.add("in");revIO.unobserve(en.target)}
        });
      },{threshold:0.08,rootMargin:"0px 0px -40px 0px"});
      revealEls.forEach(function(el){revIO.observe(el)});
      /* safety: never leave content hidden */
      setTimeout(function(){revealEls.forEach(function(el){el.classList.add("in")})},6000);
    }

    /* animated counters */
    $$("[data-count]").forEach(function(el){
      var target=parseFloat(el.dataset.count),dec=parseInt(el.dataset.dec||"0",10);
      function set(v){el.textContent=v.toFixed(dec)}
      if(reduced||!("IntersectionObserver" in window)){set(target);return}
      var done=false;
      var cio=new IntersectionObserver(function(es){
        if(!es[0].isIntersecting||done)return;done=true;cio.disconnect();
        var start=null;
        (function step(ts){if(!start)start=ts;var f=Math.min(1,(ts-start)/1300);
          set(target*(1-Math.pow(1-f,3)));
          if(f<1)requestAnimationFrame(step)})(performance.now());
      },{threshold:0.4});
      cio.observe(el);
    });

    /* pixel cursor follower + sparkle trail (desktop only) */
    if(!reduced&&window.matchMedia("(hover: hover) and (pointer: fine)").matches){
      var fx=document.createElement("canvas");fx.id="cursorFx";fx.setAttribute("aria-hidden","true");
      document.querySelector(".ozl").appendChild(fx);
      var fctx=fx.getContext("2d");
      function sizeFx(){fx.width=window.innerWidth;fx.height=window.innerHeight}
      sizeFx();window.addEventListener("resize",sizeFx);
      var mx=-100,my=-100,px3=-100,py3=-100,sparks=[];
      window.addEventListener("pointermove",function(e){
        mx=e.clientX;my=e.clientY;
        if(Math.random()<0.55)sparks.push({x:mx+(Math.random()-0.5)*14,y:my+(Math.random()-0.5)*14,life:1,
          c:Math.random()<0.3?"#ffc24d":"#00d4ff",s:2+Math.random()*3});
        if(sparks.length>70)sparks.splice(0,sparks.length-70);
      },{passive:true});
      var sprite=[".XX.","XOOX","XXXX","X..X"];
      (function fxLoop(t){
        fctx.clearRect(0,0,fx.width,fx.height);
        px3+=(mx-px3)*0.14;py3+=(my-py3)*0.14;
        var bob=Math.sin(t*0.008)*3;
        sprite.forEach(function(row,ry){
          for(var rx=0;rx<row.length;rx++){
            if(row[rx]===".")continue;
            fctx.fillStyle=row[rx]==="O"?"#eef4ff":"#00d4ff";
            fctx.fillRect(Math.round(px3+18+rx*4),Math.round(py3+16+bob+ry*4),4,4);
          }
        });
        sparks=sparks.filter(function(sp){return sp.life>0});
        sparks.forEach(function(sp){
          sp.life-=0.03;sp.y-=0.5;
          fctx.globalAlpha=Math.max(0,sp.life);
          fctx.fillStyle=sp.c;
          fctx.fillRect(Math.round(sp.x),Math.round(sp.y),sp.s,sp.s);
        });
        fctx.globalAlpha=1;
        requestAnimationFrame(fxLoop);
      })(0);
    }

  }, []);
  return (
    <>
      <link rel="preconnect" href="https://fonts.googleapis.com" />
      <link rel="preconnect" href="https://fonts.gstatic.com" crossOrigin="anonymous" />
      <link
        href="https://fonts.googleapis.com/css2?family=Inter:wght@400;500;600;700;800&family=JetBrains+Mono:wght@400;500;700;800&family=Silkscreen:wght@400;700&display=swap"
        rel="stylesheet"
      />
      <div ref={ref} className="ozl" dangerouslySetInnerHTML={{ __html: HTML }} />
    </>
  );
}
