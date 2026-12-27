import { fork } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { clean, split } from './text.mjs';

const PORT = 8080;
const WORKERS = 2;
// Texts per engine call. They change each other's words a little; matching subtitles worked better with 8 than with 1
const GROUP = 8;
const MAX_BODY = 1024 * 1024;
const MAX_LINES = 4000;
const MAX_CHARS = 2000;
const MAX_WAITING = 8;
const REQUEST_MS = 120_000; // waiting in the queue included
const GROUP_MS = 30_000;
const IDLE_MS = 5 * 60_000; // then the workers end and give their memory back

const { pairs } = JSON.parse(readFileSync('models.json', 'utf8'));

class HttpError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

class Worker {
  #child = null;

  stop() {
    this.#child?.kill('SIGKILL');
    this.#child = null;
  }

  #start() {
    const child = fork('worker.cjs');
    child.on('exit', () => { if (this.#child === child) this.#child = null; });
    return child;
  }

  run(models, texts, signal) {
    const child = this.#child ??= this.#start();
    return new Promise((resolve, reject) => {
      const fail = (why) => {
        done();
        if (this.#child === child) this.stop();
        reject(new Error(`translation worker ${why}`));
      };
      const onMessage = (out) => { done(); resolve(out); };
      const onExit = (code, sig) => fail(`ended (${sig ?? code})`);
      const onError = (err) => fail(`failed: ${err.message}`);
      const onAbort = () => fail('stopped, the request is over');
      const timer = setTimeout(() => fail(`gave no answer in ${GROUP_MS} ms`), GROUP_MS);
      const done = () => {
        clearTimeout(timer);
        child.off('message', onMessage).off('exit', onExit).off('error', onError);
        signal.removeEventListener('abort', onAbort);
      };
      child.on('message', onMessage).on('exit', onExit).on('error', onError);
      signal.addEventListener('abort', onAbort);
      if (signal.aborted) onAbort();
      else child.send({ models, texts }, (err) => err && onError(err));
    });
  }
}

const workers = Array.from({ length: WORKERS }, () => new Worker());

async function translate(models, lines, signal) {
  const parts = lines.map((line) => split(line.toWellFormed()));
  const todo = parts.flatMap((p) => p.flatMap((text, i) => (i % 2 && text.trim() ? [[p, i]] : [])));
  let next = 0;
  const runGroup = async (worker, texts) => {
    try {
      return await worker.run(models, texts, signal);
    } catch (err) {
      if (signal.aborted) throw err;
      console.error(`${err.message}, trying the group once more`);
      return worker.run(models, texts, signal);
    }
  };
  // Settled, not all: the next request must not start while a worker is still on this one
  const results = await Promise.allSettled(workers.map(async (worker) => {
    while (next < todo.length) {
      const group = todo.slice(next, next += GROUP);
      const texts = group.map(([p, i]) => p[i]);
      const result = await runGroup(worker, texts).catch((err) => { next = todo.length; throw err; });
      group.forEach(([p, i], n) => { p[i] = clean(texts[n], result[n]); });
    }
  }));
  const failed = results.find((r) => r.status === 'rejected');
  if (failed) throw failed.reason;
  return parts.map((p) => p.join(''));
}

// One request at a time, the others wait their turn
let tail = Promise.resolve();
let waiting = 0;
let idle;

function enqueue(job, signal) {
  if (waiting >= MAX_WAITING) throw new HttpError(503, 'busy');
  waiting++;
  const turn = tail.then(async () => {
    waiting--;
    signal.throwIfAborted();
    clearTimeout(idle);
    try {
      return await job();
    } finally {
      idle = setTimeout(() => workers.forEach((w) => w.stop()), IDLE_MS);
    }
  });
  tail = turn.catch(() => {});
  return turn;
}

async function readBody(req) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > MAX_BODY) throw new HttpError(413, `body is over ${MAX_BODY} bytes`);
    chunks.push(chunk);
  }
  try {
    return JSON.parse(Buffer.concat(chunks).toString('utf8'));
  } catch {
    throw new HttpError(400, 'body is not JSON');
  }
}

async function handleTranslate(req, signal) {
  const { from, to, lines } = (await readBody(req)) ?? {};
  if (!Array.isArray(lines) || !lines.every((l) => typeof l === 'string')) {
    throw new HttpError(400, 'lines must be a list of strings');
  }
  const models = Object.hasOwn(pairs, `${from}-${to}`) && pairs[`${from}-${to}`];
  if (!models) throw new HttpError(404, `no model for "${from}" to "${to}"`);
  if (lines.length > MAX_LINES) throw new HttpError(413, `more than ${MAX_LINES} lines`);
  const long = lines.findIndex((l) => l.length > MAX_CHARS);
  if (long >= 0) throw new HttpError(413, `line ${long} is over ${MAX_CHARS} characters`);

  const start = Date.now();
  const out = await enqueue(() => translate(models, lines, signal), signal);
  console.log(`${from}-${to}: ${lines.length} lines in ${Date.now() - start} ms`);
  return { lines: out };
}

const server = createServer({ requestTimeout: 30_000, headersTimeout: 10_000 }, async (req, res) => {
  const answer = (status, body) => {
    if (res.headersSent || res.destroyed) return;
    // A refused body is not read to its end
    if (!req.complete) res.setHeader('Connection', 'close');
    res.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify(body));
  };
  if (req.method === 'GET' && req.url === '/health') return answer(200, { status: 'ok' });
  if (req.method !== 'POST' || req.url !== '/translate') return answer(404, { error: 'not found' });

  const abort = new AbortController();
  const timer = setTimeout(() => {
    answer(504, { error: 'time limit reached' });
    abort.abort();
  }, REQUEST_MS);
  res.on('close', () => abort.abort());
  try {
    answer(200, await handleTranslate(req, abort.signal));
  } catch (err) {
    if (!(err instanceof HttpError) && !abort.signal.aborted) console.error(err.message);
    answer(err.status ?? 500, { error: err.message });
  } finally {
    clearTimeout(timer);
  }
});

process.on('SIGTERM', () => {
  workers.forEach((w) => w.stop());
  process.exit();
});

// Refuses to start with a model that does not work; Docker tries again
const never = new AbortController().signal;
for (const models of Object.values(pairs)) {
  await enqueue(() => Promise.all(workers.map((w) => w.run(models, ['Hello.'], never))), never);
}
server.listen(PORT, () => console.log(`listening on ${PORT}`));
