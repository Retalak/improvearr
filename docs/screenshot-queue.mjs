// Retakes docs/screenshot-queue.png, the Queue page screenshot at the top of the README.
//
// It serves the built web UI with made-up queue data in place of a running improvearr,
// opens the Queue page in headless Chromium, expands the Severance group and saves a
// full-page screenshot of an 1800x1001 window at 2x. Times are relative to now, so every run looks the same.
//
// Needs Node and Playwright with Chromium (not a dependency of this repo). From the repo root:
//
//   make ui                                  # build the UI into internal/web/dist/app
//   npm install -g playwright && npx playwright install chromium   # once, if needed
//   NODE_PATH=$(npm root -g) node docs/screenshot-queue.mjs
//
// The page is drawn in Inter, so install that font for a matching result.
// Optional arguments: the built UI's directory and the output file.
import { createRequire } from 'node:module'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

// Loaded with require so NODE_PATH can point at a global install.
const { chromium } = createRequire(import.meta.url)('playwright')

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const dist = path.resolve(process.argv[2] ?? path.join(root, 'internal/web/dist/app'))
const out = path.resolve(process.argv[3] ?? path.join(root, 'docs/screenshot-queue.png'))
if (!fs.existsSync(path.join(dist, 'index.html'))) {
  console.error(`No built UI in ${dist}: run "make ui" first.`)
  process.exit(1)
}
const now = Date.now()
const min = 60000
const GB = 1024 ** 3
const iso = (t) => new Date(t).toISOString()

let id = 0
// due: minutes until the hold ends; delay: total delay minutes (for the group progress bar).
function cand(o) {
  const due = now + o.due * min + 30000
  return {
    id: ++id,
    groupKey: o.group ?? `g${id}`,
    source: 'prowlarr',
    protocol: 'torrent',
    publishDate: iso(now - o.delay * min),
    itemIds: o.items ?? [id * 100],
    unmatched: false,
    qualityRank: 10,
    revision: 1,
    status: 'held',
    firstSeen: iso(due - o.delay * min),
    holdUntil: iso(due),
    progress: 0,
    stageAt: iso(now),
    manual: false,
    skipDelay: false,
    ...o,
    size: o.size * GB,
  }
}

const sevEps = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10].map((n) => 1000 + n)
const rows = [
  cand({ instance: 'Sonarr', mediaTitle: 'The Bear', itemLabel: 'S03E04', title: 'The.Bear.S03E04.REPACK.1080p.HULU.WEB-DL.DDP5.1.H.264-NTb', indexer: 'BroadcasTheNet', size: 1.9, quality: 'WEBDL-1080p', formatScore: 1700, revision: 2, current: 'WEBDL-1080p (1700)', reason: 'proper/repack of the same quality', due: 4, delay: 30, skipDelay: true }),
  cand({ group: 'shogun', instance: 'Sonarr 4K', mediaTitle: 'Shōgun', itemLabel: 'S01E06', title: 'Shogun.2024.S01E06.Ladies.of.the.Willow.World.2160p.DSNP.WEB-DL.DDP5.1.DV.HDR.H.265-FLUX', indexer: 'BroadcasTheNet', size: 9.6, quality: 'WEBDL-2160p', formatScore: 2650, current: 'WEBDL-2160p (1900)', reason: 'custom format score 1900 → 2650 (+750)', due: 50, delay: 120, items: [2006] }),
  cand({ group: 'shogun', instance: 'Sonarr 4K', mediaTitle: 'Shōgun', itemLabel: 'S01E06', title: 'Shogun.2024.S01E06.2160p.WEB.h265-ETHEL', indexer: 'TorrentLeech', size: 7.1, quality: 'WEBDL-2160p', formatScore: 2300, current: 'WEBDL-2160p (1900)', reason: 'custom format score 1900 → 2300 (+400)', due: 50, delay: 100, items: [2006] }),
  cand({ group: 'sev', instance: 'Sonarr', mediaTitle: 'Severance', itemLabel: 'S02E01–S02E10 (10 eps)', title: 'Severance.S02.1080p.ATVP.WEB-DL.DDP5.1.Atmos.H.264-FLUX', indexer: 'BroadcasTheNet', size: 38.4, quality: 'WEBDL-1080p', formatScore: 1850, current: Array(10).fill('WEBRip-1080p (350)').join(', '), reason: 'better quality WEBDL-1080p > WEBRip-1080p', due: 145, delay: 360, items: sevEps }),
  cand({ group: 'sev', instance: 'Sonarr', mediaTitle: 'Severance', itemLabel: 'S02E10', title: 'Severance.S02E10.Cold.Harbor.1080p.ATVP.WEB-DL.DDP5.1.Atmos.H.264-NTb', indexer: 'IPTorrents', size: 4.1, quality: 'WEBDL-1080p', formatScore: 1650, current: 'WEBRip-1080p (350)', reason: 'better quality WEBDL-1080p > WEBRip-1080p', due: 145, delay: 300, items: [1010] }),
  cand({ group: 'sev', instance: 'Sonarr', mediaTitle: 'Severance', itemLabel: 'S02E09', title: 'Severance.S02E09.1080p.WEB.h264-ETHEL', indexer: 'TorrentLeech', size: 3.2, quality: 'WEBDL-1080p', formatScore: 1200, current: 'WEBRip-1080p (350)', reason: 'better quality WEBDL-1080p > WEBRip-1080p', due: 145, delay: 320, items: [1009] }),
  cand({ instance: 'Radarr', mediaTitle: 'Dune: Part Two (2024)', itemLabel: '', title: 'Dune.Part.Two.2024.1080p.BluRay.DDP7.1.x264-ZoroSenpai', indexer: 'PassThePopcorn', size: 18.7, quality: 'Bluray-1080p', formatScore: 2100, current: 'WEBDL-1080p (1600)', reason: 'better quality Bluray-1080p > WEBDL-1080p', due: 200, delay: 360 }),
  cand({ instance: 'Sonarr', mediaTitle: 'Slow Horses', itemLabel: 'S04E02', title: 'Slow.Horses.S04E02.Hello.Goodbye.1080p.ATVP.WEB-DL.DDP5.1.Atmos.H.264-FLUX', indexer: 'DrunkenSlug', protocol: 'usenet', size: 2.8, quality: 'WEBDL-1080p', formatScore: 1850, current: 'WEBDL-1080p (1200)', reason: 'custom format score 1200 → 1850 (+650)', due: 225, delay: 360 }),
  cand({ instance: 'Radarr 4K', source: 'autobrr', mediaTitle: 'Oppenheimer (2023)', itemLabel: '', title: 'Oppenheimer.2023.2160p.UHD.BluRay.REMUX.DV.HDR.HEVC.DTS-HD.MA.5.1-FGT', indexer: 'Aither', size: 74.2, quality: 'Remux-2160p', formatScore: 3400, current: 'WEBDL-2160p (2250)', reason: 'better quality Remux-2160p > WEBDL-2160p', due: 350, delay: 480 }),
  cand({ instance: 'Radarr', mediaTitle: 'Past Lives (2023)', itemLabel: '', title: 'Past.Lives.2023.1080p.BluRay.DD5.1.x264-SbR', indexer: 'NZBgeek', protocol: 'usenet', size: 11.3, quality: 'Bluray-1080p', formatScore: 1900, current: 'HDTV-1080p (0)', reason: 'better quality Bluray-1080p > HDTV-1080p', due: 395, delay: 480 }),
  cand({ instance: 'Radarr 4K', source: 'autobrr', mediaTitle: 'Blade Runner 2049 (2017)', itemLabel: '', title: 'Blade.Runner.2049.2017.2160p.UHD.BluRay.x265.10bit.HDR.TrueHD.7.1.Atmos-W4NK3R', indexer: 'Aither', size: 52.6, quality: 'Bluray-2160p', formatScore: 2800, current: 'Bluray-2160p (1450)', reason: 'custom format score 1450 → 2800 (+1350)', due: 475, delay: 600 }),
]

const status = {
  version: '0.1.3',
  update: { version: '0.1.3', channel: 'stable', install: 'docker', enabled: true, checked: iso(now - 42 * min), available: false },
  counts: { held: rows.length, downloading: 2, importing: 1, imported: 148 },
  queued: 8,
  instances: [
    { name: 'Sonarr', kind: 'sonarr', mode: 'import', ok: true },
    { name: 'Sonarr 4K', kind: 'sonarr', mode: 'import', ok: true },
    { name: 'Radarr', kind: 'radarr', mode: 'import', ok: true },
    { name: 'Radarr 4K', kind: 'radarr', mode: 'push', ok: true },
    { name: 'Prowlarr', kind: 'indexers', ok: true, sync: { last: iso(now - 4 * min), next: iso(now + 11 * min), result: { releases: 412, new: 37, queued: 2 } } },
  ],
  downloadClients: [
    { name: 'qBittorrent', kind: 'torrent', ok: true },
    { name: 'SABnzbd', kind: 'usenet', ok: true },
  ],
  monitoring: [{ name: 'Tracearr', kind: 'playback', ok: true }],
}

const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml' }
const server = http.createServer((req, res) => {
  const u = new URL(req.url, 'http://x')
  if (u.pathname === '/api/v1/status') return json(res, status)
  if (u.pathname === '/api/v1/candidates') {
    res.setHeader('X-Total-Count', String(status.queued))
    return json(res, rows)
  }
  const f = path.join(dist, u.pathname === '/' ? 'index.html' : u.pathname)
  if (!f.startsWith(dist) || !fs.existsSync(f)) return res.writeHead(404).end()
  res.writeHead(200, { 'Content-Type': types[path.extname(f)] ?? 'application/octet-stream' })
  fs.createReadStream(f).pipe(res)
})
function json(res, body) {
  res.writeHead(200, { 'Content-Type': 'application/json' })
  res.end(JSON.stringify(body))
}
await new Promise((r) => server.listen(0, r))
const port = server.address().port

const browser = await chromium.launch()
const page = await browser.newPage({ viewport: { width: 1800, height: 1001 }, deviceScaleFactor: 2, colorScheme: 'dark' })
await page.goto(`http://localhost:${port}/#queue`)
// The UI asks for the system font; pin Inter so the result doesn't depend on the machine.
await page.addStyleTag({ content: 'body, button, input, select { font-family: Inter, system-ui, sans-serif !important; }' })
await page.waitForSelector('tbody.group')
// Open the Severance group to show its season pack and the episodes held with it.
const groups = page.locator('tbody.group')
const n = await groups.count()
for (let i = 0; i < n; i++) {
  const g = groups.nth(i)
  if ((await g.locator('.group-name').innerText()).includes('Severance')) await g.locator('.group-toggle button').click()
}
await page.mouse.move(0, 0)
await page.waitForTimeout(400)
await page.screenshot({ path: out, fullPage: true })
await browser.close()
server.close()
console.log(`Saved ${out}`)
