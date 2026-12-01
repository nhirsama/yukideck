import { useState } from 'react';
import Icon from '@mdi/react';
import {
  mdiAirConditioner,
  mdiAirHumidifier,
  mdiAirPurifier,
  mdiCctv,
  mdiCurtains,
  mdiFan,
  mdiHomeAutomation,
  mdiLightbulbOutline,
  mdiLockOutline,
  mdiPowerSocketAu,
  mdiRobotVacuum,
  mdiRouterWireless,
  mdiSpeaker,
  mdiThermometer,
  mdiToggleSwitchOutline,
} from '@mdi/js';
import { mijiaApi } from './api';

const CATEGORY_MDI_MAP: Record<string, string> = {
  plug: mdiPowerSocketAu,
  router: mdiRouterWireless,
  light: mdiLightbulbOutline,
  air_conditioner: mdiAirConditioner,
  air_purifier: mdiAirPurifier,
  humidifier: mdiAirHumidifier,
  vacuum: mdiRobotVacuum,
  sensor: mdiThermometer,
  switch: mdiToggleSwitchOutline,
  camera: mdiCctv,
  curtain: mdiCurtains,
  lock: mdiLockOutline,
  fan: mdiFan,
  speaker: mdiSpeaker,
};

interface DeviceIconProps {
  category: string;
  name: string;
  iconApiPath?: string;
  hasIcon?: boolean;
  className?: string;
  size?: number;
}

export function DeviceIcon({
  category,
  name,
  iconApiPath,
  hasIcon,
  className = 'h-10 w-10',
  size = 0.95,
}: DeviceIconProps) {
  const [imgFailed, setImgFailed] = useState(false);
  const showImage = Boolean(iconApiPath && hasIcon && !imgFailed);
  const mdiPath = CATEGORY_MDI_MAP[category] ?? mdiHomeAutomation;

  return (
    <div
      className={`shrink-0 rounded-xl border border-zinc-200/80 bg-white flex items-center justify-center overflow-hidden ${className}`}
    >
      {showImage ? (
        <img
          src={mijiaApi.iconUrl(iconApiPath!)}
          alt={name}
          loading="lazy"
          className="h-full w-full object-contain p-1"
          onError={() => setImgFailed(true)}
        />
      ) : (
        <Icon path={mdiPath} size={size} className="text-zinc-600" />
      )}
    </div>
  );
}
