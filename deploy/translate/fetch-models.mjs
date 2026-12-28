// Image build only: downloads the models of models.json and checks the unpacked files.
import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { gunzipSync } from 'node:zlib';

const { baseUrl, models } = JSON.parse(readFileSync('models.json', 'utf8'));

for (const [id, { path, files }] of Object.entries(models)) {
  mkdirSync(`models/${id}`, { recursive: true });
  for (const [part, { name, sha256 }] of Object.entries(files)) {
    const res = await fetch(`${baseUrl}/${path}/${name}.gz`, { signal: AbortSignal.timeout(300_000) });
    if (!res.ok) throw new Error(`${name}: HTTP ${res.status}`);
    const data = gunzipSync(Buffer.from(await res.arrayBuffer()));
    const got = createHash('sha256').update(data).digest('hex');
    if (got !== sha256) throw new Error(`${name}: sha256 is ${got}, expected ${sha256}`);
    writeFileSync(`models/${id}/${part}`, data);
    console.log(id, part, data.length);
  }
}
