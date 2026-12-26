/** 极简 IndexedDB Promise 封装（无第三方依赖，H5 / App webview / fake-indexeddb 通用）。 */

export interface IdbRequest<T> extends IDBRequest<T> {}

export function openDatabase(
  name: string,
  version: number,
  upgrade: (db: IDBDatabase) => void,
  factory: IDBFactory = indexedDB,
): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const req = factory.open(name, version);
    req.onupgradeneeded = () => upgrade(req.result);
    req.onblocked = () => reject(new Error('indexedDB blocked'));
    req.onerror = () => reject(req.error ?? new Error('indexedDB open failed'));
    req.onsuccess = () => resolve(req.result);
  });
}

function requestToPromise<T>(req: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    req.onerror = () => reject(req.error ?? new Error('indexedDB request failed'));
    req.onsuccess = () => resolve(req.result);
  });
}

export function idbGet<T>(db: IDBDatabase, store: string, key: IDBValidKey): Promise<T | undefined> {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readonly');
    const req = tx.objectStore(store).get(key);
    req.onerror = () => reject(req.error ?? new Error('indexedDB get failed'));
    req.onsuccess = () => resolve(req.result as T | undefined);
  });
}

export function idbPut(db: IDBDatabase, store: string, value: unknown, key?: IDBValidKey): Promise<void> {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readwrite');
    const os = tx.objectStore(store);
    if (key === undefined) os.put(value);
    else os.put(value, key);
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error ?? new Error('indexedDB put failed'));
    tx.onabort = () => reject(tx.error ?? new Error('indexedDB put aborted'));
  });
}

export function idbDelete(db: IDBDatabase, store: string, key: IDBValidKey): Promise<void> {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readwrite');
    tx.objectStore(store).delete(key);
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error ?? new Error('indexedDB delete failed'));
    tx.onabort = () => reject(tx.error ?? new Error('indexedDB delete aborted'));
  });
}

export interface IdbEntry<T = unknown> {
  key: IDBValidKey;
  value: T;
}

/** 读取整个 store 的 key/value（顺序无关）。 */
export function idbGetAllEntries<T = unknown>(db: IDBDatabase, store: string): Promise<IdbEntry<T>[]> {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readonly');
    const os = tx.objectStore(store);
    const keysReq = os.getAllKeys();
    const valuesReq = os.getAll();
    let keys: IDBValidKey[] | null = null;
    let values: T[] | null = null;
    const finish = (): void => {
      if (keys && values) {
        const out: IdbEntry<T>[] = [];
        for (let i = 0; i < keys.length; i += 1) out.push({ key: keys[i]!, value: values[i]! });
        resolve(out);
      }
    };
    keysReq.onerror = () => reject(keysReq.error ?? new Error('indexedDB keys failed'));
    valuesReq.onerror = () => reject(valuesReq.error ?? new Error('indexedDB values failed'));
    keysReq.onsuccess = () => {
      keys = keysReq.result as IDBValidKey[];
      finish();
    };
    valuesReq.onsuccess = () => {
      values = valuesReq.result as T[];
      finish();
    };
  });
}

export function idbClear(db: IDBDatabase, store: string): Promise<void> {
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readwrite');
    tx.objectStore(store).clear();
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error ?? new Error('indexedDB clear failed'));
  });
}

export function idbDeleteAll(db: IDBDatabase, store: string, keys: IDBValidKey[]): Promise<void> {
  if (keys.length === 0) return Promise.resolve();
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readwrite');
    const os = tx.objectStore(store);
    for (const k of keys) os.delete(k);
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error ?? new Error('indexedDB delete failed'));
  });
}

export { requestToPromise };
