/**
 * Workspace lookup and metadata-only access checks.
 *
 * dsh's live `workspaceRegistry` service is authoritative; the on-disk storage
 * (`<dsh home>/storages/workspace.json`) is the fallback for a route call that
 * arrives before the service is injected (and for older builds). Everything here
 * reads metadata only — no workspace file content is opened.
 */
import { accessSync, constants, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { dshHome, errorCode } from './paths.ts';
import type { WorkspaceRegistryLike } from './types.ts';

export interface WorkspaceRecord {
  id: string;
  path: string;
  title: string;
}

/** `tables.workspaces[id]` as written by the storage unit. */
interface StoredWorkspace {
  path?: unknown;
  title?: unknown;
  /** v3 storage: the workspace's directory lives in `tables.environments`. */
  defaultEnvironmentId?: unknown;
}

interface StoredEnvironment {
  resources?: unknown;
}

interface WorkspaceStorage {
  unit?: { name?: unknown; version?: unknown };
  tables?: {
    workspaces?: Record<string, StoredWorkspace | null | undefined>;
    environments?: Record<string, StoredEnvironment | null | undefined>;
  };
}

/** Treat parsed JSON values as objects only when they are plain record-like values. */
function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

export interface WorkspaceHealth extends WorkspaceRecord {
  exists: boolean;
  directory: boolean;
  readable: boolean;
  writable: boolean;
  /** `errno` code of the first failing check; empty when fully healthy. */
  error: string;
}

/** The live registry, while the host has it injected. */
let workspaceRegistry: WorkspaceRegistryLike | null = null;

/** Bind / unbind the live registry (the effect disposer passes `null`). */
export function setWorkspaceRegistry(registry: WorkspaceRegistryLike | null): void {
  workspaceRegistry = registry;
}

/** Main directory of a registry entry's default environment, or `null`. */
function registryPath(environmentId: unknown, registry: WorkspaceRegistryLike | null): string | null {
  if (typeof environmentId !== 'string' || !environmentId) return null;
  const environments = registry?.environments;
  if (!environments || typeof environments.mainDirectory !== 'function') return null;
  try {
    const path = environments.mainDirectory(environmentId);
    return typeof path === 'string' && path ? path : null;
  } catch {
    return null; // unknown environment: skip the entry instead of throwing
  }
}

/** Turn one registry entry into a workspace record, or `null`. */
function toRecord(value: unknown, registry: WorkspaceRegistryLike | null): WorkspaceRecord | null {
  if (typeof value !== 'object' || value === null) return null;
  const entry = value as { id?: unknown; path?: unknown; title?: unknown; defaultEnvironmentId?: unknown };
  if (entry.id === null || entry.id === undefined) return null;
  const id = String(entry.id);
  if (!id) return null;
  // v2 entries carry `path`; v3 entries name their default environment instead.
  const path = typeof entry.path === 'string' && entry.path
    ? entry.path
    : registryPath(entry.defaultEnvironmentId, registry);
  if (!path) return null;
  return { id, path, title: typeof entry.title === 'string' ? entry.title : '' };
}

function registryRecords(): WorkspaceRecord[] {
  try {
    if (!workspaceRegistry || typeof workspaceRegistry.list !== 'function') return [];
    const list = workspaceRegistry.list();
    if (!Array.isArray(list)) return [];
    return list.map((value) => toRecord(value, workspaceRegistry))
      .filter((record): record is WorkspaceRecord => record !== null);
  } catch {
    return [];
  }
}

/** Parse `<dsh home>/storages/workspace.json`; `null` when absent or unreadable. */
function readStorage(): WorkspaceStorage | null {
  try {
    const file = join(dshHome(), 'storages', 'workspace.json');
    const data = JSON.parse(readFileSync(file, 'utf8')) as WorkspaceStorage;
    return isRecord(data) ? data as WorkspaceStorage : null;
  } catch {
    return null; // storage may be absent or mid-write
  }
}

/** Directory path of a workspace record, across storage schema versions.
 *
 * - v2: `tables.workspaces[id].path` is the directory.
 * - v3: the record carries `defaultEnvironmentId` and no `path`; the directory
 *   is the first `dir` resource of `tables.environments[id].resources`.
 */
function storedPath(data: WorkspaceStorage, record: StoredWorkspace | null | undefined): string | null {
  if (!isRecord(record)) return null;
  if (typeof record.path === 'string' && record.path) return record.path;
  const environmentId = record.defaultEnvironmentId;
  if (typeof environmentId !== 'string' || !environmentId) return null;
  const tables = data.tables;
  if (!isRecord(tables)) return null;
  const environments = tables.environments;
  if (!isRecord(environments)) return null;
  const environment = environments[environmentId];
  if (!isRecord(environment)) return null;
  const resources = environment.resources;
  if (!Array.isArray(resources)) return null;
  for (const resource of resources) {
    if (!isRecord(resource)) continue;
    const { kind, path } = resource;
    if (kind === 'dir' && typeof path === 'string' && path) return path;
  }
  return null;
}

/** One workspace from the disk registry. */
function workspaceFromDisk(id: string): WorkspaceRecord | null {
  const data = readStorage();
  if (!data) return null;
  const record = data.tables?.workspaces?.[id];
  const path = storedPath(data, record);
  if (!path) return null;
  const title = record && typeof record.title === 'string' ? record.title : '';
  return { id, path, title };
}

/** One workspace, live registry first and the storage file second. */
export function lookupWorkspace(id: string): WorkspaceRecord | null {
  const found = registryRecords().find((workspace) => workspace.id === id);
  return found ?? workspaceFromDisk(id);
}

/** All known workspaces, deduplicated by id (registry wins). */
export function listWorkspaces(): WorkspaceRecord[] {
  const found = new Map<string, WorkspaceRecord>();
  for (const record of registryRecords()) found.set(record.id, record);

  const data = readStorage();
  const records = data?.tables?.workspaces;
  if (data && isRecord(records)) {
    for (const [id, record] of Object.entries(records)) {
      if (found.has(id)) continue;
      const path = storedPath(data, record);
      if (!path) continue;
      found.set(id, { id, path, title: isRecord(record) && typeof record.title === 'string' ? record.title : '' });
    }
  }

  return [...found.values()];
}

/** Metadata-only read/write check for one workspace. */
export function workspaceHealth(id: string): WorkspaceHealth | null {
  const workspace = lookupWorkspace(id);
  if (!workspace) return null;

  const result: WorkspaceHealth = {
    id: workspace.id,
    path: workspace.path,
    title: workspace.title,
    exists: false,
    directory: false,
    readable: false,
    writable: false,
    error: '',
  };

  try {
    const stat = statSync(workspace.path);
    result.exists = true;
    result.directory = stat.isDirectory();
    if (!result.directory) {
      result.error = 'ENOTDIR';
      return result;
    }
  } catch (error) {
    result.error = errorCode(error, 'ENOENT');
    return result;
  }

  try {
    accessSync(workspace.path, constants.R_OK);
    result.readable = true;
  } catch (error) {
    result.error = errorCode(error, 'EACCES');
  }

  try {
    accessSync(workspace.path, constants.W_OK);
    result.writable = true;
  } catch (error) {
    if (!result.error) result.error = errorCode(error, 'EACCES');
  }

  return result;
}
