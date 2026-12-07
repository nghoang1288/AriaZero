import { createContext, useContext } from 'react';

export interface SmartDownloadContextValue {
  isDragging: boolean;
}

export const SmartDownloadContext = createContext<SmartDownloadContextValue>({
  isDragging: false,
});

export function useSmartDownload(): SmartDownloadContextValue {
  return useContext(SmartDownloadContext);
}
