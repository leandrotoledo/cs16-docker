// End-to-end check: drives cs16-web in a browser like an admin would, with
// fakehlds standing in for the game server and for a player. See README.md
// (Development) for the setup it expects. Needs Playwright with Chromium.
const { chromium } = require('playwright');
const { spawn, execSync } = require('child_process');
const SHOTS = (process.env.SHOTS || require('os').tmpdir() + '/cs16-web-shots') + '/';
require('fs').mkdirSync(SHOTS, { recursive: true });
const URL = 'http://127.0.0.1:8027/';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const log = (...a) => console.log('[e2e]', ...a);
let joinN = 0;

function join(name) {
  // A separate container on the compose network = "another PC on the LAN".
  const cname = 'e2e-player-' + Date.now() + '-' + (++joinN);
  const p = spawn('docker', ['run', '--name', cname, '--network', 'cs16-docker_default', 'cs16-fakehlds:dev',
    'join', '-server', 'cs16-server:27015', '-name', name]);
  p.cname = cname;
  p.out = '';
  p.stdout.on('data', (d) => { p.out += d; });
  p.done = new Promise((r) => p.on('exit', (code) => r(code)));
  return p;
}
async function waitFor(fn, what, ms = 15000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { if (await fn()) return; await sleep(200); }
  throw new Error('timeout waiting for ' + what);
}
async function clickTab(page, name) { await page.click(`#tabs a[href="#${name}"]`); }
async function okBox(page) { await page.click('.overlay button.default'); }

(async () => {
  const browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 900, height: 640 }, deviceScaleFactor: 2 });
  page.on('pageerror', (e) => log('PAGE ERROR', e.message));
  page.on('response', (r) => { if (r.status() >= 400 && r.url().includes('/api/') && !r.url().endsWith('/session')) r.text().then((t) => log('HTTP', r.status(), r.request().method(), r.url().split('/api/')[1], t.trim())); });
  await page.goto(URL);
  await page.waitForSelector('#login:not([hidden])');
  await page.fill('#l-pass', 'wrong-password');
  await page.click('#login-form button');
  await waitFor(async () => (await page.textContent('#login-err')).includes('Incorrect'), 'login error');
  log('wrong password rejected:', await page.textContent('#login-err'));
  await page.screenshot({ path: SHOTS + '00-login.png' });
  await page.fill('#l-pass', process.env.WEB_PASSWORD || 'lanparty2004');
  await page.click('#login-form button');
  // The server autostarts with the container: stop it to get the dialog.
  await page.waitForSelector('#running:not([hidden]), #start:not([hidden])');
  if (await page.isVisible('#running')) {
    await waitFor(async () => (await page.textContent('#main-status')).includes('running'), 'autostarted server ready', 30000);
    log('autostarted with the container:', await page.textContent('#main-status'));
    await page.click('#running button[aria-label=Close]');
    await okBox(page);
  }
  await page.waitForSelector('#start:not([hidden])', { timeout: 20000 });
  await sleep(11000);
  log('stopped from the page; container health:', execSync("docker inspect -f '{{.State.Health.Status}}' cs16-server").toString().trim());

  // Launch dialog
  await page.fill('#f-name', 'LAN Party 2004');
  await page.selectOption('#f-max', '16');
  await page.fill('#f-rcon', 's3cretRcon');
  await page.focus('#f-name');
  await page.screenshot({ path: SHOTS + '01-start-dialog.png' });
  await page.screenshot({ path: SHOTS + '01b-start-dialog-crop.png', clip: await page.locator('#start').boundingBox() });
  await page.click('#start-btn');
  await page.waitForSelector('#running:not([hidden])', { timeout: 20000 });
  await waitFor(async () => (await page.textContent('#main-status')).includes('running'), 'server ready', 30000);
  log('server running; main status =', await page.textContent('#main-status'));
  log('processes:', execSync('docker top cs16-server -o pid,ppid,pgid,args').toString().trim().split('\n')
    .filter((l) => /tini|cs16-web|fakehlds/.test(l)).map((l) => l.replace(/\s+/g, ' ').slice(0, 100)).join(' | '));
  log('autoexec.cfg:', execSync('docker exec cs16-server cat cstrike/autoexec.cfg').toString().split('\n')
    .filter((l) => /^(hostname|sv_lan)/.test(l)).join(' | '));
  log('docker socket inside container?', execSync('docker exec cs16-server sh -c "test -S /var/run/docker.sock && echo yes || echo no"').toString().trim());
  await page.screenshot({ path: SHOTS + '02-main.png' });

  // Join and see our own connect in the Console tab
  await clickTab(page, 'console');
  const p1 = join('Leandro');
  await waitFor(() => p1.out.includes('JOIN-RESULT'), 'join');
  log('player 1:', p1.out.trim());
  await waitFor(async () => (await page.textContent('#console')).includes('"Leandro<'), 'connect line in console');
  const lines = await page.$$eval('#console div', (d) => d.map((x) => x.textContent));
  log('console shows:', lines.find((l) => l.includes('connected, address')));
  await page.fill('#console-cmd', 'status');
  await page.click('#console-form button');
  await waitFor(async () => (await page.textContent('#console')).includes('1 users'), 'status output');
  log('rcon password visible anywhere in console?', (await page.textContent('#console')).includes('s3cretRcon'));
  await page.screenshot({ path: SHOTS + '03-console.png' });

  // Players tab: kick
  await clickTab(page, 'players');
  await waitFor(async () => (await page.$$('#players tbody tr')).length === 1, 'player row');
  log('players row:', (await page.textContent('#players tbody tr')).replace(/\s+/g, ' '));
  await page.click('#players tbody tr');
  await page.screenshot({ path: SHOTS + '04-players.png' });
  await page.click('button[data-action=kick]');
  await page.screenshot({ path: SHOTS + '05-kick-confirm.png' });
  await okBox(page);
  log('player 1 exit code', await p1.done, '->', p1.out.trim().split('\n').pop());
  await waitFor(async () => (await page.$$('#players tbody tr')).length === 0, 'player removed after kick');
  log('players after kick: 0 rows');

  // Rejoin and ban (LAN mode -> IP ban)
  const p2 = join('Leandro');
  await waitFor(() => p2.out.includes('JOIN-RESULT'), 'rejoin');
  log('rejoin after kick:', p2.out.trim());
  await waitFor(async () => (await page.$$('#players tbody tr')).length === 1, 'player row again');
  await page.click('#players tbody tr');
  await page.click('button[data-action=ban]');
  log('ban dialog says:', (await page.textContent('.overlay p')).replace(/\n+/g, ' '));
  await page.screenshot({ path: SHOTS + '06-ban-confirm.png' });
  await okBox(page);
  log('player 2 exit code', await p2.done, '->', p2.out.trim().split('\n').pop());
  const p3 = join('Leandro');
  log('rejoin after ban: exit', await p3.done, '->', p3.out.trim());

  await clickTab(page, 'bans');
  await waitFor(async () => (await page.$$('#bans tbody tr')).length === 1, 'ban row');
  log('bans row:', (await page.textContent('#bans tbody tr')).replace(/\s+/g, ' '));
  await page.click('button[data-action=add-ban]');
  await page.fill('#b-value', 'STEAM_ID_LAN');
  await page.screenshot({ path: SHOTS + '07-add-ban.png' });
  await okBox(page);
  await page.waitForSelector('.overlay p');
  log('adding STEAM_ID_LAN ->', await page.textContent('.overlay p'));
  await okBox(page);
  await page.click('#bans tbody tr');
  await page.screenshot({ path: SHOTS + '08-bans.png' });

  // Statistics & Configure
  await clickTab(page, 'statistics');
  await sleep(16000);
  await page.screenshot({ path: SHOTS + '09-statistics.png' });
  await clickTab(page, 'configure');
  await waitFor(async () => (await page.$$('#cvars tbody tr')).length > 5, 'cvars');
  await page.click('#cvars tbody tr:nth-child(3)');
  await page.fill('#c-value', '30');
  await page.click('button[data-action=set-cvar]');
  await waitFor(async () => (await page.textContent('#cvars tbody tr:nth-child(3)')).includes('30'), 'cvar refresh');
  log('mp_timelimit row now:', (await page.textContent('#cvars tbody tr:nth-child(3)')).replace(/\s+/g, ' '));
  await page.screenshot({ path: SHOTS + '10-configure.png' });

  // Change map
  await clickTab(page, 'main');
  await page.selectOption('#m-map', 'de_inferno');
  await page.click('button[data-action=changelevel]');
  await waitFor(async () => (await page.textContent('#console')).includes('Started map "de_inferno"'), 'Started map line in log feed');
  log('log feed confirms:', (await page.$$eval('#console div', (d) => d.map((x) => x.textContent))).filter((l) => l.includes('Started map')).pop());
  await page.screenshot({ path: SHOTS + '02b-main-after-map.png' });

  // Stop, restart (container is recreated), ban must stick
  await page.click('button[data-action=stop]');
  await okBox(page);
  await page.waitForSelector('#start:not([hidden])', { timeout: 30000 });
  log('stopped from the page; container state:', execSync("docker inspect -f '{{.State.Status}}' cs16-server").toString().trim());
  await page.screenshot({ path: SHOTS + '11-stopped.png' });
  await page.fill('#f-rcon', 'anotherPw');
  await page.click('#start-btn');
  await page.waitForSelector('#running:not([hidden])', { timeout: 20000 });
  await waitFor(async () => (await page.textContent('#main-status')).includes('running'), 'ready again', 30000);
  log('listip.cfg pre-seeded into the new container:', execSync('docker exec cs16-server cat /opt/steam/hlds/cstrike/listip.cfg').toString().trim());
  const p4 = join('Leandro');
  log('rejoin after server restart: exit', await p4.done, '->', p4.out.trim());

  // Restart the whole container: settings, running state and ban survive.
  const t0 = Date.now();
  execSync('docker restart -t 15 cs16-server');
  log('docker restart took', ((Date.now() - t0) / 1000).toFixed(1) + 's');
  for (let i = 0; ; i++) { try { await page.goto(URL); break; } catch (e) { if (i > 50) throw e; await sleep(300); } }
  await page.waitForSelector('#login:not([hidden])');
  await page.fill('#l-pass', process.env.WEB_PASSWORD || 'lanparty2004');
  await page.click('#login-form button');
  await page.waitForSelector('#running:not([hidden])', { timeout: 20000 });
  await waitFor(async () => (await page.textContent('#main-status')).includes('running'), 'ready after container restart', 30000);
  log('after container restart: name =', await page.inputValue('#m-name'), '| bans =', (await page.$$('#bans tbody tr')).length);
  const p4b = join('Leandro');
  log('rejoin after container restart: exit', await p4b.done, '->', p4b.out.trim());

  // Remove ban -> can join again
  await clickTab(page, 'bans');
  await page.click('#bans tbody tr');
  await page.click('button[data-action=remove-ban]');
  await okBox(page);
  await waitFor(async () => (await page.$$('#bans tbody tr')).length === 0, 'ban removed');
  const p5 = join('Leandro');
  await waitFor(() => p5.out.includes('JOIN-RESULT'), 'join after unban');
  log('join after unban:', p5.out.trim());
  execSync('docker stop -t 1 ' + p5.cname);
  await browser.close();
  log('DONE');
})().catch((e) => { console.error('[e2e] FAILED', e); process.exit(1); });
