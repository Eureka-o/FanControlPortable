'use client';

import { useEffect, type ReactNode } from 'react';
import { LazyMotion, MotionConfig, domAnimation } from 'framer-motion';
import { useAppStore } from '../store/app-store';

export default function MotionProvider({ children }: { children: ReactNode }) {
  const onBattery = useAppStore((state) => state.onBattery);

  useEffect(() => {
    const root = document.documentElement;
    if (onBattery) {
      root.dataset.powerMode = 'battery';
    } else {
      delete root.dataset.powerMode;
    }
    return () => {
      delete root.dataset.powerMode;
    };
  }, [onBattery]);

  return (
    <MotionConfig reducedMotion={onBattery ? 'always' : 'user'}>
      <LazyMotion features={domAnimation} strict>
        {children}
      </LazyMotion>
    </MotionConfig>
  );
}
