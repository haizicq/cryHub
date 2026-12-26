import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import { getBridge, parseAppError, type PersonalDir, type PersonalFile, type UploadFileInput } from '@/api';

export const usePersonalStore = defineStore('personal', () => {
  const dirs = ref<PersonalDir[]>([]);
  const filesByDir = ref<Record<string, PersonalFile[]>>({});
  const currentDirId = ref<string | null>(null);
  const loading = ref(false);
  const uploading = ref(false);

  const currentFiles = computed<PersonalFile[]>(() => filesByDir.value[currentDirId.value ?? 'root'] ?? []);
  const rootDirs = computed(() => dirs.value.filter((d) => d.parentId === null));
  const currentDirs = computed(() => dirs.value.filter((d) => d.parentId === (currentDirId.value ?? null)));
  const breadcrumbs = computed<PersonalDir[]>(() => {
    const out: PersonalDir[] = [];
    let cur = currentDirId.value ? dirs.value.find((d) => d.id === currentDirId.value) : null;
    while (cur) {
      out.unshift(cur);
      cur = cur.parentId ? (dirs.value.find((d) => d.id === cur!.parentId) ?? null) : null;
    }
    return out;
  });

  function setCurrentDir(dirId: string | null): void {
    currentDirId.value = dirId;
  }

  async function loadDirs(): Promise<PersonalDir[]> {
    try {
      dirs.value = await getBridge().personalFiles.dirs();
      return dirs.value;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function loadFiles(dirId: string | null = currentDirId.value): Promise<PersonalFile[]> {
    loading.value = true;
    try {
      const list = await getBridge().personalFiles.listFiles(dirId);
      filesByDir.value = { ...filesByDir.value, [dirId ?? 'root']: list };
      return list;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      loading.value = false;
    }
  }

  async function refresh(dirId: string | null = currentDirId.value): Promise<void> {
    await loadDirs();
    await loadFiles(dirId);
  }

  async function createDir(name: string, parentId: string | null = currentDirId.value): Promise<PersonalDir> {
    try {
      const dir = await getBridge().personalFiles.createDir(name, parentId);
      dirs.value = [...dirs.value, dir];
      return dir;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function renameDir(dirId: string, name: string): Promise<PersonalDir> {
    try {
      const dir = await getBridge().personalFiles.renameDir(dirId, name);
      dirs.value = dirs.value.map((d) => (d.id === dir.id ? dir : d));
      return dir;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function moveDir(dirId: string, parentId: string | null): Promise<PersonalDir> {
    try {
      const dir = await getBridge().personalFiles.moveDir(dirId, parentId);
      dirs.value = dirs.value.map((d) => (d.id === dir.id ? dir : d));
      return dir;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function deleteDir(dirId: string, recursive = false): Promise<void> {
    try {
      await getBridge().personalFiles.deleteDir(dirId, recursive);
      dirs.value = dirs.value.filter((d) => d.id !== dirId && d.parentId !== dirId);
      delete filesByDir.value[dirId];
      filesByDir.value = { ...filesByDir.value };
      if (currentDirId.value === dirId) currentDirId.value = null;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function uploadBytes(dirId: string | null, files: UploadFileInput[]): Promise<PersonalFile[]> {
    uploading.value = true;
    try {
      const list = await getBridge().personalFiles.uploadBytes(dirId, files);
      const key = dirId ?? 'root';
      filesByDir.value = { ...filesByDir.value, [key]: [...list, ...(filesByDir.value[key] ?? [])] };
      return list;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      uploading.value = false;
    }
  }

  async function uploadPicked(dirId: string | null, paths: string[]): Promise<PersonalFile[]> {
    uploading.value = true;
    try {
      const list = await getBridge().personalFiles.uploadFiles(dirId, paths);
      const key = dirId ?? 'root';
      filesByDir.value = { ...filesByDir.value, [key]: [...list, ...(filesByDir.value[key] ?? [])] };
      return list;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      uploading.value = false;
    }
  }

  /** 通过系统文件选择后立即加密入库。 */
  async function pickAndUpload(dirId: string | null = currentDirId.value): Promise<PersonalFile[]> {
    const picked = await getBridge().system.pickFiles();
    const files: UploadFileInput[] = [];
    for (const p of picked) {
      if (p.bytes) files.push({ name: p.name, mime: p.mime ?? null, bytes: p.bytes });
    }
    if (files.length === 0) return [];
    return uploadBytes(dirId, files);
  }

  async function renameFile(fileId: string, name: string): Promise<PersonalFile> {
    try {
      const file = await getBridge().personalFiles.renameFile(fileId, name);
      const key = file.dirId ?? 'root';
      filesByDir.value = { ...filesByDir.value, [key]: (filesByDir.value[key] ?? []).map((f) => (f.id === file.id ? file : f)) };
      return file;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function moveFile(fileId: string, dirId: string | null): Promise<PersonalFile> {
    try {
      const file = await getBridge().personalFiles.moveFile(fileId, dirId);
      for (const key of Object.keys(filesByDir.value)) {
        filesByDir.value[key] = (filesByDir.value[key] ?? []).filter((f) => f.id !== fileId);
      }
      const key = dirId ?? 'root';
      filesByDir.value = { ...filesByDir.value, [key]: [file, ...(filesByDir.value[key] ?? [])] };
      return file;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function deleteFile(fileId: string): Promise<void> {
    try {
      await getBridge().personalFiles.deleteFile(fileId);
      for (const key of Object.keys(filesByDir.value)) {
        filesByDir.value[key] = (filesByDir.value[key] ?? []).filter((f) => f.id !== fileId);
      }
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function importAttachment(transferId: string, dirId: string | null = currentDirId.value): Promise<PersonalFile> {
    try {
      const file = await getBridge().personalFiles.importAttachment(transferId, dirId);
      const key = dirId ?? 'root';
      filesByDir.value = { ...filesByDir.value, [key]: [file, ...(filesByDir.value[key] ?? [])] };
      return file;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  function clear(): void {
    dirs.value = [];
    filesByDir.value = {};
    currentDirId.value = null;
  }

  return {
    dirs,
    filesByDir,
    currentDirId,
    loading,
    uploading,
    currentFiles,
    rootDirs,
    currentDirs,
    breadcrumbs,
    setCurrentDir,
    loadDirs,
    loadFiles,
    refresh,
    createDir,
    renameDir,
    moveDir,
    deleteDir,
    uploadBytes,
    uploadPicked,
    pickAndUpload,
    renameFile,
    moveFile,
    deleteFile,
    importAttachment,
    clear,
  };
});
