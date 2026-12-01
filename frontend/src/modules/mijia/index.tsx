import { lazy } from 'react';
import { Home } from 'lucide-react';
import type { FrontendModule } from '@/core/module';

const MijiaPage = lazy(() => import('./MijiaPage'));
const MijiaSettingsPanel = lazy(() => import('./MijiaSettingsPanel'));

export const mijiaModule: FrontendModule = {
  id: 'mijia',
  name: '米家',
  description: '只读同步米家设备状态、用电量与功率趋势',
  icon: Home,
  basePath: '/mijia',
  routes: [{ path: '/mijia', element: <MijiaPage /> }],
  settingsPanel: {
    label: '米家',
    component: MijiaSettingsPanel,
  },
};
