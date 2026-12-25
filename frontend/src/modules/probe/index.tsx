import { lazy } from 'react';
import { Server } from 'lucide-react';
import type { FrontendModule } from '@/core/module';

const ProbePage = lazy(() => import('./ProbePage'));
const ProbeDetailPage = lazy(() => import('./ProbeDetailPage'));

export const probeModule: FrontendModule = {
  id: 'probe',
  name: '服务器探针',
  description: '单向轻量服务器探针：硬件规格、物理内存/磁盘用量、重启保留流量与历史趋势',
  icon: Server,
  basePath: '/probe',
  routes: [
    { path: '/probe', element: <ProbePage /> },
    { path: '/probe/:nodeId', element: <ProbeDetailPage /> },
  ],
};
