import './polyfills';
import '@fontsource/inter/latin-400.css';
import '@fontsource/inter/latin-ext-400.css';
import '@fontsource/inter/latin-600.css';
import '@fontsource/inter/latin-ext-600.css';
import '@fontsource/inter/latin-800.css';
import '@fontsource/inter/latin-ext-800.css';
import './styles.css';
import { createRoot } from 'react-dom/client';
import App from './App';
import { initSpatial } from './nav/spatial';
import { initCaps } from './lib/stream';
import { installAppKey } from './lib/appKey';
import { installVoiceSearch } from './lib/voiceSearch';

installAppKey(import.meta.env.VITE_TV_APP_KEY || '');
initSpatial();
installVoiceSearch();
// The panel resolution (HDR "auto") comes from a quick Luna call; start without waiting for it
initCaps();
createRoot(document.getElementById('root')!).render(<App />);
