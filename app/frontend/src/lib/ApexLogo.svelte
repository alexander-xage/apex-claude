<script lang="ts">
  import apexcodeLogoIcon from '../assets/icons/apexcode-logo.svg';

  interface Props {
    variant?: 'mark' | 'icon';
    size?: number;
    accentCore?: boolean;
    decorative?: boolean;
    className?: string;
  }

  let {
    variant = 'mark',
    size = 18,
    accentCore = false,
    decorative = true,
    className = '',
  }: Props = $props();
</script>

{#if variant === 'icon'}
  <img
    src={apexcodeLogoIcon}
    width={size}
    height={size}
    alt={decorative ? '' : 'ApexCode'}
    aria-hidden={decorative ? 'true' : undefined}
    draggable="false"
    class="apex-logo-img {className}"
  />
{:else}
  <svg
    viewBox="0 0 512 512"
    width={size}
    height={size}
    fill="none"
    aria-hidden={decorative ? 'true' : undefined}
    role={decorative ? undefined : 'img'}
    aria-label={decorative ? undefined : 'ApexCode'}
    class="apex-logo-svg {className}"
  >
    <path
      d="M 84.78 418.00 A 12.00 12.00 0 0 1 74.39 400.00 L 242.14 109.45 A 16.00 16.00 0 0 1 269.86 109.45 L 295.84 154.45 A 10.00 10.00 0 0 1 295.84 164.45 L 152.91 412.00 A 12.00 12.00 0 0 1 142.52 418.00 Z"
      fill="currentColor"
    />
    <path
      d="M 306.23 202.45 A 10.00 10.00 0 0 1 323.55 202.45 L 437.61 400.00 A 12.00 12.00 0 0 1 427.22 418.00 L 369.48 418.00 A 12.00 12.00 0 0 1 359.09 412.00 L 275.05 266.45 A 10.00 10.00 0 0 1 275.05 256.45 Z"
      fill="currentColor"
    />
    <path
      d="M 264.66 304.45 A 10.00 10.00 0 0 0 247.34 304.45 L 221.78 348.72 A 10.00 10.00 0 0 0 221.78 358.72 L 247.34 403.00 A 10.00 10.00 0 0 0 264.66 403.00 L 290.22 358.72 A 10.00 10.00 0 0 0 290.22 348.72 Z"
      fill={accentCore ? 'var(--accent)' : 'currentColor'}
    />
  </svg>
{/if}

<style>
  .apex-logo-img,
  .apex-logo-svg {
    display: inline-block;
    flex-shrink: 0;
    user-select: none;
    pointer-events: none;
  }
</style>
