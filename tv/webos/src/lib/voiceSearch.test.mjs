// Run in a node:24 container: node --test src/lib/voiceSearch.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { voiceText } from './voiceSearch.ts';

const intent = { intent: 'SearchContent', intentParam: 'Çukur', languageCode: 'tr-TR', voiceEngine: 'thinQtv' };

test('the text comes from contentTarget, as an object or as JSON', () => {
  assert.equal(voiceText({ contentTarget: intent }), 'Çukur');
  assert.equal(voiceText({ contentTarget: JSON.stringify(intent) }), 'Çukur');
  assert.equal(voiceText(JSON.stringify({ contentTarget: intent })), 'Çukur');
});

test('fields at the top level count too', () => {
  assert.equal(voiceText(intent), 'Çukur');
  assert.equal(voiceText({ ...intent, intent: 'PlayContent' }), 'Çukur');
});

test('a keyword search (q=...)', () => {
  assert.equal(voiceText({ contentTarget: 'q=the%20mentalist' }), 'the mentalist');
  assert.equal(voiceText({ contentTarget: 'q=100% kurt' }), '100% kurt');
});

test('other launches are no search', () => {
  for (const raw of [undefined, null, '', '{}', {}, 'text', [], { contentTarget: 'v=1' }, { intent: 'Other', intentParam: 'x' },
    { contentTarget: { intent: 'SearchContent', intentParam: '$INTENT_PARAM' } }, { contentTarget: { intent: 'SearchContent' } }]) {
    assert.equal(voiceText(raw), '');
  }
});

test('spaces are cleaned and long text is cut to the search field length', () => {
  assert.equal(voiceText({ ...intent, intentParam: '  gilmore \n girls ' }), 'gilmore girls');
  assert.equal(voiceText({ ...intent, intentParam: 'a'.repeat(200) }).length, 60);
});
