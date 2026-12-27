// One translation process. Any error ends it; server.mjs starts a new one.
const { readFileSync } = require('node:fs');
const threads = require('node:worker_threads');

// The package expects to run in a worker thread; give it a port inside this process instead
const calls = new Map();
let deliver;
let serial = 0;
threads.parentPort = {
  on: (_, listener) => { deliver = listener; },
  postMessage: ({ id, result, error }) => {
    const { resolve, reject } = calls.get(id);
    calls.delete(id);
    if (error) reject(new Error(error.message));
    else resolve(result);
  },
};
require('./node_modules/@browsermt/bergamot-translator/worker/translator-worker.js');

const call = (name, ...args) => new Promise((resolve, reject) => {
  const id = ++serial;
  calls.set(id, { resolve, reject });
  deliver({ id, name, args });
});

const ready = call('initialize', { cacheSize: 0 });
const loaded = new Set();

async function load(id) {
  if (loaded.has(id)) return;
  const read = (part) => new Uint8Array(readFileSync(`${__dirname}/models/${id}/${part}`)).buffer;
  const [from, to] = id.split('-');
  await call('loadTranslationModel', { from, to }, {
    model: read('model'), shortlist: read('shortlist'), vocabs: [read('vocab')], qualityModel: null,
  });
  loaded.add(id);
}

process.on('message', async ({ models, texts }) => {
  await ready;
  for (const id of models) await load(id);
  const out = await call('translate', {
    models: models.map((id) => ({ from: id.split('-')[0], to: id.split('-')[1] })),
    texts: texts.map((text) => ({ text, html: false })),
  });
  process.send(out.map((r) => r.target.text));
});
process.on('disconnect', () => process.exit());
