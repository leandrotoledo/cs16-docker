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

async function setCheck(page, id, want) {
  if ((await page.isChecked('#' + id)) !== want) await page.click(`label[for="${id}"]`);
}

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

  // Launch dialog (verify Enable Bots expands cleanly with zero overflow, then start unchecked first)
  await page.fill('#f-name', 'LAN Party 2004');
  await page.selectOption('#f-max', '16');
  await page.fill('#f-rcon', 's3cretRcon');
  if (await page.isVisible('#f-bot-mode')) throw new Error('#f-bot-mode should be hidden when #f-bots is unchecked');
  await setCheck(page, 'f-bots', true);
  if (!(await page.isVisible('#f-bot-mode'))) throw new Error('#f-bot-mode should be visible when #f-bots is checked');
  await page.selectOption('#f-bot-mode', 'normal');
  if ((await page.textContent('#f-bot-quota-label')).trim() !== 'Bot count') throw new Error('expected Bot count label');
  await page.selectOption('#f-bot-mode', 'fill');
  if ((await page.textContent('#f-bot-quota-label')).trim() !== 'Target players') throw new Error('expected Target players label');
  const startOverflow = await page.$eval('#start', (el) => el.scrollWidth > el.clientWidth);
  if (startOverflow) throw new Error('#start dialog has horizontal overflow');
  await page.screenshot({ path: SHOTS + '01c-start-dialog-bots.png', clip: await page.locator('#start').boundingBox() });
  await setCheck(page, 'f-bots', false);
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

  // Live Bots tab: enable 3 fixed bots immediately (wait-for-player off), verify Main/Players & BOT Ban guard, then disable
  const runningOverflow = await page.$eval('#running', (el) => el.scrollWidth > el.clientWidth);
  if (runningOverflow) throw new Error('#running window has horizontal overflow');
  await clickTab(page, 'bots');
  await setCheck(page, 'b-enabled', true);
  await page.selectOption('#b-mode', 'normal');
  await page.selectOption('#b-quota', '3');
  await page.selectOption('#b-diff', '3');
  await setCheck(page, 'b-wait', false);
  await page.click('button[data-action=apply-bots]');
  await waitFor(async () => (await page.textContent('#bots-status')).includes('applied'), 'bots applied status');
  await page.screenshot({ path: SHOTS + '10b-bots-tab.png' });
  await clickTab(page, 'players');
  await waitFor(async () => (await page.$$('#players tbody tr')).length === 3, '3 bots spawned live');
  log('players count with bots:', await page.textContent('#players-count'));
  if (!(await page.textContent('#players-count')).includes('3 bots')) throw new Error('expected (3 bots) in #players-count');
  await page.click('#players tbody tr');
  if (!(await page.isDisabled('button[data-action=ban]'))) throw new Error('Ban button must be disabled when a BOT row is selected');
  if (await page.isDisabled('button[data-action=kick]')) throw new Error('Kick button should stay enabled on BOT row');
  await page.screenshot({ path: SHOTS + '10c-players-bots.png' });
  await clickTab(page, 'main');
  if (!(await page.inputValue('#m-players')).includes('3 bots')) throw new Error('expected (3 bots) in #m-players');
  await clickTab(page, 'bots');
  await setCheck(page, 'b-enabled', false);
  await page.click('button[data-action=apply-bots]');
  await waitFor(async () => (await page.textContent('#bots-status')).includes('disabled'), 'bots disabled status');
  await clickTab(page, 'players');
  await waitFor(async () => (await page.$$('#players tbody tr')).length === 0, 'bots removed live');
  await clickTab(page, 'main');

  // Stop, restart from Start dialog WITH bots enabled (fill=6, wait-for-player=true), ban + bots must stick
  await page.click('button[data-action=stop]');
  await okBox(page);
  await page.waitForSelector('#start:not([hidden])', { timeout: 30000 });
  log('stopped from the page; container state:', execSync("docker inspect -f '{{.State.Status}}' cs16-server").toString().trim());
  await page.screenshot({ path: SHOTS + '11-stopped.png' });
  await page.fill('#f-rcon', 's3cretRcon');
  await setCheck(page, 'f-bots', true);
  await page.selectOption('#f-bot-mode', 'fill');
  await page.selectOption('#f-bot-quota', '6');
  await page.selectOption('#f-bot-diff', '2');
  await setCheck(page, 'f-bot-wait', true);
  await page.click('#start-btn');
  await page.waitForSelector('#running:not([hidden])', { timeout: 20000 });
  await waitFor(async () => (await page.textContent('#main-status')).includes('running'), 'ready again', 30000);
  log('listip.cfg pre-seeded into the new container:', execSync('docker exec cs16-server cat /opt/steam/hlds/cstrike/listip.cfg').toString().trim());
  log('bots.cfg written on start:', execSync('docker exec cs16-server cat /opt/steam/hlds/cstrike/bots.cfg').toString().trim().replace(/\n/g, ' | '));
  // Empty server with wait-for-player=1 -> 0 bots before a human joins
  if ((await page.$$('#players tbody tr')).length !== 0) throw new Error('expected 0 bots while waiting for human player');
  const p4 = join('Leandro');
  log('rejoin after server restart: exit', await p4.done, '->', p4.out.trim());

  // Restart the whole container: settings (including bots), running state, cached yapb graph symlink, and ban survive.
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
  await clickTab(page, 'bots');
  if (!(await page.isChecked('#b-enabled')) || (await page.inputValue('#b-quota')) !== '6') {
    throw new Error('bot settings did not persist across container restart');
  }
  const p4b = join('Leandro');
  log('rejoin after container restart: exit', await p4b.done, '->', p4b.out.trim());

  // Remove ban -> human joins -> fill=6 automatically adds 5 bots!
  await clickTab(page, 'bans');
  await page.click('#bans tbody tr');
  await page.click('button[data-action=remove-ban]');
  await okBox(page);
  await waitFor(async () => (await page.$$('#bans tbody tr')).length === 0, 'ban removed');
  const p5 = join('Leandro');
  await waitFor(() => p5.out.includes('JOIN-RESULT'), 'join after unban');
  log('join after unban:', p5.out.trim());
  await clickTab(page, 'players');
  await waitFor(async () => (await page.$$('#players tbody tr')).length === 6, '1 human + 5 fill bots');
  log('fill mode active after human join:', await page.textContent('#players-count'));
  execSync('docker stop -t 1 ' + p5.cname);
  await browser.close();
  log('DONE');
})().catch((e) => { console.error('[e2e] FAILED', e); process.exit(1); });
