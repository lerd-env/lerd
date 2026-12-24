import type { DndEvent } from 'svelte-dnd-action';

// use:dndzone typed these events itself; {@attach} does not, so declare them here.
declare module 'svelte/elements' {
  interface HTMLAttributes<T> {
    onconsider?: (e: CustomEvent<DndEvent<any>>) => void;
    onfinalize?: (e: CustomEvent<DndEvent<any>>) => void;
  }
}
