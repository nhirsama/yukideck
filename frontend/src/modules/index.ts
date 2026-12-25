import type { FrontendModule } from '@/core/module';
import { storageModule } from './storage';
import { plannerModule } from './planner';
import { aiUsageModule } from './ai_usage';
import { assetsModule } from './assets';
import { clipboardModule } from './clipboard';
import { screenTimeModule } from './screen_time';
import { mijiaModule } from './mijia';
import { probeModule } from './probe';

/**
 * Single frontend module registry.
 * Adding a new tool module only requires creating src/modules/<name>/ and adding it below.
 */
export const registeredModules: FrontendModule[] = [
  storageModule,
  plannerModule,
  aiUsageModule,
  assetsModule,
  clipboardModule,
  screenTimeModule,
  mijiaModule,
  probeModule,
];
