/** What the Web IDE keeps in the browser: the changes which aren't committed yet, in IndexedDB as the files may be big. */

const open = () => new Promise<IDBDatabase>((done, fail) => {
  const request = indexedDB.open("gitness-ide", 1);
  request.onupgradeneeded = () => request.result.createObjectStore("drafts");
  request.onsuccess = () => done(request.result);
  request.onerror = () => fail(request.error);
});

const run = async <T>(mode: IDBTransactionMode, action: (drafts: IDBObjectStore) => IDBRequest<T>) => {
  const db = await open();
  try {
    return await new Promise<T>((done, fail) => {
      const transaction = db.transaction("drafts", mode);
      const request = action(transaction.objectStore("drafts"));
      transaction.oncomplete = () => done(request.result);
      transaction.onerror = transaction.onabort = () => fail(transaction.error);
    });
  } finally {
    db.close();
  }
};

export const drafts = {
  read: <T>(key: string) => run<T | undefined>("readonly", (s) => s.get(key)),
  write: (key: string, value: unknown) => run("readwrite", (s) => s.put(value, key)),
  remove: (key: string) => run("readwrite", (s) => s.delete(key)),
};
