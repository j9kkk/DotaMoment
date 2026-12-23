import { cn } from '../utils/cn';

interface BrandMarkProps {
  size?: number;
  showWordmark?: boolean;
  uppercase?: boolean;
  className?: string;
}

export function BrandMark({
  size = 24,
  showWordmark = true,
  uppercase = false,
  className,
}: BrandMarkProps) {
  return (
    <span className={cn('inline-flex items-center gap-2 select-none', className)}>
      <svg width={size} height={size} viewBox="0 0 28 28" fill="none" aria-hidden="true">
        <defs>
          <linearGradient id="dmBrandGrad" x1="2" y1="2" x2="26" y2="26" gradientUnits="userSpaceOnUse">
            <stop stopColor="#E5484D" />
            <stop offset="1" stopColor="#F0B849" />
          </linearGradient>
        </defs>
        <path
          d="M14 2L24.5 7.5V16.2C24.5 21.4 20 24.8 14 26.5C8 24.8 3.5 21.4 3.5 16.2V7.5L14 2Z"
          fill="url(#dmBrandGrad)"
          fillOpacity="0.2"
          stroke="url(#dmBrandGrad)"
          strokeWidth="1.8"
        />
        <path d="M11.5 9.8L18.8 14L11.5 18.2V9.8Z" fill="url(#dmBrandGrad)" />
      </svg>
      {showWordmark && (
        <span
          className={cn(
            'font-extrabold tracking-tight text-white',
            uppercase ? 'text-[15px] tracking-[0.06em]' : 'text-[16px]',
          )}
        >
          {uppercase ? 'DOTAMOMENT' : 'DotaMoment'}
        </span>
      )}
    </span>
  );
}
