import { useEffect, useState } from 'react';
import { useCatalog } from '../services/catalog';
import { cn } from '../utils/cn';
import { heroPortraitURL } from '../utils/heroes';

interface HeroPortraitProps {
  heroId?: number;
  heroName?: string;
  heroCn?: string;
  heroSlug?: string;
  size?: 'sm' | 'md' | 'lg';
  className?: string;
}

const SIZE_CLASSES: Record<'sm' | 'md' | 'lg', string> = {
  sm: 'w-9 h-6 rounded-[5px] text-[10px]',
  md: 'w-14 h-8 rounded-md text-xs',
  lg: 'w-16 h-10 rounded-lg text-xs',
};

export function HeroPortrait({
  heroId,
  heroName,
  heroCn,
  heroSlug,
  size = 'md',
  className,
}: HeroPortraitProps) {
  useCatalog();
  const [failed, setFailed] = useState(false);
  const src = heroPortraitURL({ heroId, heroName, heroCn, heroSlug });

  useEffect(() => {
    setFailed(false);
  }, [src]);
  const label = (heroCn || heroName || 'D2').trim();
  const initial = Array.from(label).slice(0, 2).join('');

  if (!src || failed) {
    return (
      <div
        className={cn(
          'flex shrink-0 items-center justify-center border border-white/15 bg-gradient-to-br from-[#1d2230] to-[#0d0f15] font-bold text-white/75 select-none',
          SIZE_CLASSES[size],
          className,
        )}
        aria-hidden="true"
      >
        {initial}
      </div>
    );
  }

  return (
    <img
      src={src}
      alt={label}
      loading="lazy"
      onError={() => setFailed(true)}
      className={cn(
        'shrink-0 object-cover border border-white/15 bg-[#090b10] shadow-md',
        SIZE_CLASSES[size],
        className,
      )}
    />
  );
}
