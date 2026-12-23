import React from 'react';
import ReactDOM from 'react-dom/client';
import 'antd/dist/reset.css';
import { RoundJobApp } from '@roundjob/console-shell';
import { CustomDiagPage } from './CustomDiagPage';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <RoundJobApp
      branding={{
        title: 'Custom RoundJob Distro',
        subtitle: 'Zero-Fork Embedded Console',
        footer: 'Custom Distribution powered by RoundJob SDK',
      }}
      extraPlugins={[
        {
          pluginId: 'custom-diag',
          routes: {
            'custom.diag': CustomDiagPage,
            '/plugins/custom-diag': CustomDiagPage,
          },
        },
      ]}
    />
  </React.StrictMode>,
);
