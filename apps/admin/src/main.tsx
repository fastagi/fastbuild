import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { AppProviders } from '@/app/providers';
import { i18nReady } from '@/i18n';
import '@/styles/globals.css';

const root = document.getElementById('root');

if (!root) {
  throw new Error('Application root element is missing');
}

void i18nReady.then(() => {
  createRoot(root).render(
    <StrictMode>
      <AppProviders />
    </StrictMode>,
  );
});
