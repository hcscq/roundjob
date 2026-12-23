import React from 'react';
import ReactDOM from 'react-dom/client';
import 'antd/dist/reset.css';
import { RoundJobApp } from '@roundjob/console-shell';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <RoundJobApp />
  </React.StrictMode>,
);
