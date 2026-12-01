import { mkdir, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
const proof = process.env.JAI_ACCEPT_PROOF;
await mkdir(proof, { recursive: true });
async function until(check, timeout = 90_000) {
  const end = Date.now() + timeout;
  let last;
  do {
    try { const result = await check(); if (result) return result; }
    catch (error) { last = error; }
    await delay(1000);
  } while (Date.now() < end);
  throw Error('Timed out waiting for ' + check.name + ' ' + (last?.message || ''));
}
async function connect() {
  const pages = await fetch('http://127.0.0.1:19222/json/list', {signal: AbortSignal.timeout(3000)}).then(r => r.json());
  const page = pages.find(p => p.type === 'page' && /tauri\.localhost|tauri:\/\//i.test(p.url));
  if (!page) throw Error('No Tauri page: ' + JSON.stringify(pages.map(p=>[p.type,p.url])));
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  let seq = 0;
  const pending = new Map();
  ws.onmessage = e => {
    const data = JSON.parse(e.data);
    const resolve = pending.get(data.id);
    if (resolve) { pending.delete(data.id); resolve(data); }
  };
  async function call(method, params = {}) {
    const id = ++seq;
    const promise = new Promise(resolve => pending.set(id, resolve));
    ws.send(JSON.stringify({id,method,params}));
    const response = await Promise.race([promise,delay(5000).then(()=>{throw Error('No response to '+method);})]);
    if (response.error) throw Error(response.error.message);
    return response.result;
  }
  return {
    eval: async expression => (await call('Runtime.evaluate', {expression,returnByValue:true})).result.value,
    snap: async name => writeFile(join(proof,name+'.png'),Buffer.from((await call('Page.captureScreenshot')).data,'base64')),
    close: () => ws.close(),
  };
}
const old = await until(connect);
const footer = "Array.from(document.querySelectorAll('button')).find(b=>b.title.startsWith('点击')&&b.title.includes('更新'))";
await until(async function oldVersionVisible(){return old.eval(footer+"?.innerText.includes('0.2.0-beta.17')");});
await old.snap('01-installed-beta17');
console.log('Verified installed beta.17. Waiting for production to advertise the signed update.');
const manifestURL = 'https://jieshangai.com/client-dist/updates/stable/latest.json';
await until(async function publishedRelease() {
  const manifest = await fetch(manifestURL, {signal: AbortSignal.timeout(10_000), cache: 'no-store'}).then(r => r.json());
  if (manifest.version === '0.2.0-beta.18') return true;
  await delay(15_000);
  return false;
}, 25 * 60_000);
await old.eval(footer+'?.click()');
await until(async function releaseOffered(){return old.eval("document.querySelector('[role=dialog]')?.innerText.includes('更新至 0.2.0-beta.18')");});
await old.snap('02-production-update-offer');
await old.eval("Array.from(document.querySelectorAll('[role=dialog] button')).find(b=>b.innerText.includes('下载并更新')).click()");
console.log('Confirmed the beta.18 update in the installed beta.17 desktop client.');
old.close();
const updated = await until(async function relaunchedVersion(){
  const app = await connect();
  if (await app.eval(footer+"?.innerText.includes('0.2.0-beta.18')")) return app;
  app.close();
  return false;
},300_000);
await updated.snap('03-relaunched-beta18');
updated.close();
console.log('Verified that the relaunched Windows app displays 0.2.0-beta.18.');
