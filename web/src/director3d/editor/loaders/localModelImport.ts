import { saveLocalModelFile } from "./localModelStorage";

const LOCAL_MODEL_EXTENSION_RE = /\.(fbx|obj|glb|gltf)$/i;

function readFileAsDataUrl(file: File) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader();

    reader.addEventListener("load", () => {
      if (typeof reader.result === "string") {
        resolve(reader.result);
        return;
      }

      reject(new Error("模型文件读取失败"));
    });
    reader.addEventListener("error", () => reject(reader.error ?? new Error("模型文件读取失败")));
    reader.readAsDataURL(file);
  });
}

export async function readLocalModelFile(file: File) {
  if (!LOCAL_MODEL_EXTENSION_RE.test(file.name)) {
    throw new Error("当前仅支持 FBX / OBJ / GLB / GLTF 模型文件");
  }

  const id = crypto.randomUUID();
  // 原始 Blob 进 IndexedDB，场景只记短地址；失败才退回 data URL。
  const cached = await saveLocalModelFile(id, file).catch(() => false);

  return {
    id,
    fileName: file.name,
    name: file.name.replace(LOCAL_MODEL_EXTENSION_RE, ""),
    url: cached ? `idb://${id}` : await readFileAsDataUrl(file),
  };
}
