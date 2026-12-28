// docker run --rm -v "$PWD/deploy/translate:/app:ro" -w /app node:24.21.0-alpine3.24 node --test
import assert from 'node:assert/strict';
import test from 'node:test';
import { clean, split } from './text.mjs';

test('split takes speakers apart and nothing else', () => {
  for (const [line, want] of [
    ['- Yes. - No.', ['- ', 'Yes.', ' - ', 'No.']],
    ['-Yes? -"No."', ['-', 'Yes?', ' -', '"No."']],
    ['- Yes.\n- No.', ['- ', 'Yes.', '\n- ', 'No.']],
    ['Yes.\n- No.', ['', 'Yes.', '\n- ', 'No.']],
    ['- But I-- - No.', ['- ', 'But I--', ' - ', 'No.']],
    ['- [sighs] - No. -', ['- ', '[sighs]', ' - ', 'No.', ' -', '']],
    ['- - Yes.', ['- - ', 'Yes.']],
    ['- -', ['- -', '']],
    ['- A well-known I-I guess.', ['- ', 'A well-known I-I guess.']],
    ['- From 9 - 5. - Oh.', ['- ', 'From 9 - 5.', ' - ', 'Oh.']],
    ['- I thought - never mind.', ['- ', 'I thought - never mind.']],
    ['I was there. - Never mind.', ['', 'I was there. - Never mind.']],
    ['- How cold? -5 degrees.', ['- ', 'How cold? -5 degrees.']],
    ['-5 degrees.', ['', '-5 degrees.']],
    ['', ['', '']],
  ]) {
    assert.deepEqual(split(line), want);
    assert.equal(want.join(''), line);
  }
});

test('clean keeps the dashes of the source', () => {
  for (const [source, target, want] of [
    ['Do not.', '- Yapmayın.', 'Yapmayın.'],
    ['What? Me?', '- - Ne? - Ben mi?', 'Ne? Ben mi?'],
    ['Sorry. Did I?', 'Pardon. - Öyle mi?', 'Pardon. Öyle mi?'],
    ['From 9 to 5', '9 - 5 arası', '9-5 arası'],
    ['And Bob—', 'Ve Bob -', 'Ve Bob-'],
    ['Jokes--old jokes.', 'Şakalar - eski şakalar.', 'Şakalar, eski şakalar.'],
    ['I thought - never mind.', 'Düşündüm - boşver.', 'Düşündüm - boşver.'],
    ['Minus five.', '-5.', '-5.'],
    ['Look, I know - I know.', 'Bak, biliyorum, biliyorum.', 'Bak, biliyorum - biliyorum.'],
    ['Here - or so I heard.', 'Burada ya da ben duydum.', 'Burada ya da ben duydum.'],
  ]) assert.equal(clean(source, target), want);
});

test('clean keeps music signs and texts without words', () => {
  assert.equal(clean('♪ La la ♪', '# La la #'), '♪ La la ♪');
  assert.equal(clean('# La la #', '# La la #'), '# La la #');
  for (const text of ['♪ ♪', '...', '😀']) assert.equal(clean(text, 'Hayır.'), text);
});
