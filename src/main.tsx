import React from 'react';
import ReactDOM from 'react-dom/client';
import App from './App';
import './styles.css';
import './feature.css';
import './compact.css';

ReactDOM.createRoot(document.getElementById('root') as HTMLElement).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>
);
