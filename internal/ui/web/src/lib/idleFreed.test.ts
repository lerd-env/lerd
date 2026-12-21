import { describe, it, expect } from 'vitest';
import { addFreed, asleepLabel } from './idleFreed';

describe('addFreed', () => {
  it('adds up what each owner freed, and how much of it was in the VM', () => {
    expect(addFreed([{ bytes: 100, in_vm_bytes: 100 }, undefined, { bytes: 50 }])).toEqual({ bytes: 150, in_vm_bytes: 100 });
    expect(addFreed([])).toEqual({ bytes: 0, in_vm_bytes: 0 });
  });
});

describe('asleepLabel', () => {
  const MB = 1024 * 1024;

  it('keeps the plain count while nothing freed is known', () => {
    expect(asleepLabel(2, 5, { bytes: 0, in_vm_bytes: 0 })).toBe('2/5 suspended');
  });

  it('says freed on the host plainly', () => {
    expect(asleepLabel(2, 5, { bytes: 300 * MB, in_vm_bytes: 0 })).toBe('2/5 suspended, about 300 MB freed');
  });

  // Memory freed in the Podman VM stays with the VM, so it must not read as the Mac's.
  it('says the memory was freed in the VM when it all was', () => {
    expect(asleepLabel(2, 5, { bytes: 300 * MB, in_vm_bytes: 300 * MB })).toBe('2/5 suspended, about 300 MB freed in the VM');
  });

  it('splits what was freed in the VM from the rest', () => {
    expect(asleepLabel(3, 5, { bytes: 300 * MB, in_vm_bytes: 100 * MB })).toBe('3/5 suspended, about 300 MB freed, 100 MB of it in the VM');
  });
});
