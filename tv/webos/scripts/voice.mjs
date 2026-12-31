// Voice search test against the dev server: SCRIPT=voice scripts/smoke.sh
// Sends the launch events webOS sends after the remote's mic button. PLAY=1 also speaks over the player.
import { chromium } from 'playwright';
import { mkdirSync } from 'node:fs';

const APP = process.env.APP_URL || 'http://127.0.0.1:5173';
const SERVER = process.env.SERVER_URL || 'http://192.168.1.221:8252';
const OUT = process.env.OUT_DIR || '/work/out/screens';
const NOTLD = 'search:movie-10331';
const TITLE = 'night of the living dead';

mkdirSync(OUT, { recursive: true });
let failed = 0;
const check = (ok, name) => { if (!ok) failed++; console.log(`[voice] ${ok ? 'ok' : 'FAIL'} ${name}`); };

const browser = await chromium.launch({ channel: process.env.CHANNEL || undefined, args: ['--autoplay-policy=no-user-gesture-required'] });

async function open(launchParams) {
  const page = await browser.newPage({ viewport: { width: 1920, height: 1080 } });
  page.on('pageerror', e => { check(false, `page error: ${e}`); });
  if (launchParams) await page.addInitScript(p => { window.webOSSystem = { launchParams: p }; }, JSON.stringify(launchParams));
  await page.goto(`${APP}/?server=${encodeURIComponent(SERVER)}`);
  await page.waitForSelector('.profile-tile', { timeout: 20000 });
  await page.waitForSelector('.intro', { state: 'detached', timeout: 10000 });
  await page.waitForFunction(() => /^profile-/.test(document.activeElement?.getAttribute('data-nav-id') || ''));
  return page;
}
const say = (page, text) => page.evaluate(intentParam => {
  document.dispatchEvent(new CustomEvent('webOSRelaunch', {
    detail: { contentTarget: { intent: 'SearchContent', intentParam, languageCode: 'tr-TR' } },
  }));
}, text);
const fieldShows = (page, text) => page.waitForFunction(
  want => (document.querySelector('.search-field')?.textContent || '').includes(want), text, { timeout: 10000 },
).then(() => true, () => false);
const focusIs = (page, id) => page.waitForFunction(
  want => document.activeElement?.getAttribute('data-nav-id') === want, id, { timeout: 20000 },
).then(() => true, () => false);
const gone = (page, selector) => page.waitForSelector(selector, { state: 'detached', timeout: 10000 }).then(() => true, () => false);

async function warm() {
  const page = await open();
  await say(page, TITLE);
  await page.waitForTimeout(500);
  check(!(await page.$('.search-screen')), 'waits on the profile picker');
  await page.keyboard.press('Enter');
  check(await fieldShows(page, TITLE), 'opens after the profile is picked');
  check(await focusIs(page, NOTLD), 'focus goes to the first result');
  await page.screenshot({ path: `${OUT}/voice-results.png` });

  await say(page, 'gilmore girls');
  check(await fieldShows(page, 'gilmore girls'), 'a second search replaces the first');
  await page.keyboard.press('Escape');
  check(await gone(page, '.search-screen'), 'Back returns to the screen before');

  if (process.env.PLAY === '1') {
    await say(page, TITLE);
    await focusIs(page, NOTLD);
    await page.keyboard.press('Enter');
    await page.waitForSelector('[data-nav-id="detail-play"]', { timeout: 30000 });
    await page.evaluate(() => document.querySelector('[data-nav-id="detail-play"]').focus());
    await page.keyboard.press('Enter');
    await page.waitForSelector('.player', { timeout: 10000 });
    await say(page, 'gilmore girls');
    check(await gone(page, '.player') && await fieldShows(page, 'gilmore girls'), 'over the player: it closes and Search opens');
    await page.keyboard.press('Escape');
    check(await page.waitForSelector('.detail-top', { timeout: 20000 }).then(() => true, () => false), 'Back returns to the detail page');
  }
}

async function cold() {
  const page = await open({ contentTarget: { intent: 'PlayContent', intentParam: TITLE } });
  await page.keyboard.press('Enter');
  check(await fieldShows(page, TITLE), 'a cold launch by voice opens the search');
}

async function plain() {
  const page = await open({});
  await page.keyboard.press('Enter');
  await page.waitForSelector('.row .card-backdrop, .row .card-rank', { timeout: 30000 });
  check(!(await page.$('.search-screen')), 'a normal launch opens Home');
}

await Promise.all([warm(), cold(), plain()].map(p => p.catch(e => check(false, String(e)))));
await browser.close();
process.exit(failed ? 1 : 0);
