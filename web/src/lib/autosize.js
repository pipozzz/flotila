// A service's self-adjusting size (auto_size) as form fields and back.
const roomy = (v, to) => Math.ceil((v * 4) / to) * to

// The fields of a service: its bounds, else a proposal around its size.
export function autoSizeForm(z, cpu, mem) {
  return {
    memMin: z?.min_memory_mb || Math.min(128, mem), memMax: z?.max_memory_mb || Math.min(roomy(mem, 128), 65536),
    mem: z ? !!z.max_memory_mb : true, cpu: z ? !!z.max_cpu : true, cpuMin: z?.min_cpu || Math.min(100, cpu), cpuMax: z?.max_cpu || roomy(cpu, 100),
  }
}

export const autoSizeBody = (f) => ({
  ...(f.mem ? { min_memory_mb: +f.memMin, max_memory_mb: +f.memMax } : {}),
  ...(f.cpu ? { min_cpu: +f.cpuMin, max_cpu: +f.cpuMax } : {}),
})

// What is wrong with the bounds for a service of this size ('' = nothing).
export function autoSizeError(f, cpu, mem) {
  if (!f.mem && !f.cpu) return 'Choose memory, CPU or both.'
  if (f.mem && !(+f.memMin <= +mem && +mem <= +f.memMax)) return `The memory bounds must hold the current ${mem} MB.`
  if (f.cpu && !(+f.cpuMin <= +cpu && +cpu <= +f.cpuMax)) return `The CPU bounds must hold the current ${cpu} MHz.`
  return ''
}

// "128–1024 MB, 100–2000 MHz"
export const autoSizeText = (z) => [z.max_memory_mb ? `${z.min_memory_mb}–${z.max_memory_mb} MB` : '', z.max_cpu ? `${z.min_cpu}–${z.max_cpu} MHz` : ''].filter(Boolean).join(', ')
