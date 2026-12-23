import * as React from 'react';
import * as ReactDOM from 'react-dom/client';
import { App } from './App';
import './index.css';

async function bootstrap() {
  if (import.meta.env.VITE_DEMO_MODE === 'true') {
    const { installDemoMock } = await import('./demo/mockApi');
    installDemoMock();
  }

  ReactDOM.createRoot(document.getElementById('root')!).render(
    <React.StrictMode>
      <App />
    </React.StrictMode>
  );
}

void bootstrap();
