/** A model to start from: a public repository, and the files of it an app needs. */
export interface ModelPick {
  repo: string
  title: string
  about: string
  /** What reads these files, since the model runs nothing by itself. */
  runsWith: string
  /** The model's name in the project. */
  name: string
  /** Path and size in bytes. The sizes are for the list; the lookup gives the real ones. */
  files: [string, number][]
}

export interface ModelCategory { id: string; label: string; picks: ModelPick[] }

/**
 * Every repository here opens without an account, and states a license that
 * allows business use. What is shown before adding one still comes from
 * Hugging Face: a file it no longer has is simply not chosen.
 */
export const modelCategories: ModelCategory[] = [
  {
    id: "chat", label: "Chat", picks: [
      { repo: "Qwen/Qwen3-4B-GGUF", name: "qwen3-4b", title: "Qwen3 4B", about: "Small chat model that can run without a graphics card", runsWith: "llama.cpp", files: [["Qwen3-4B-Q4_K_M.gguf", 2497280256]] },
      { repo: "Qwen/Qwen3-8B-GGUF", name: "qwen3-8b", title: "Qwen3 8B", about: "Better answers, for a machine with more memory", runsWith: "llama.cpp", files: [["Qwen3-8B-Q4_K_M.gguf", 5027783488]] },
    ],
  },
  {
    id: "search", label: "Search by meaning", picks: [
      { repo: "BAAI/bge-small-en-v1.5", name: "bge-small-en", title: "BGE Small", about: "Finds related text in English", runsWith: "Sentence Transformers", files: [["1_Pooling/config.json", 190], ["config.json", 743], ["config_sentence_transformers.json", 124], ["model.safetensors", 133466304], ["modules.json", 349], ["sentence_bert_config.json", 52], ["special_tokens_map.json", 125], ["tokenizer.json", 711396], ["tokenizer_config.json", 366], ["vocab.txt", 231508]] },
      { repo: "intfloat/multilingual-e5-small", name: "e5-small", title: "E5 Small", about: "Finds related text in many languages", runsWith: "Sentence Transformers", files: [["1_Pooling/config.json", 200], ["config.json", 655], ["model.safetensors", 470641600], ["modules.json", 387], ["sentence_bert_config.json", 57], ["sentencepiece.bpe.model", 5069051], ["special_tokens_map.json", 167], ["tokenizer.json", 17082730], ["tokenizer_config.json", 443]] },
    ],
  },
  {
    id: "speech", label: "Speech to text", picks: [
      { repo: "Systran/faster-whisper-small", name: "whisper-small", title: "Whisper Small", about: "Turns speech into text, light enough for most machines", runsWith: "faster-whisper", files: [["config.json", 2370], ["model.bin", 483546902], ["tokenizer.json", 2203239], ["vocabulary.txt", 459861]] },
      { repo: "Systran/faster-whisper-large-v3", name: "whisper-large", title: "Whisper Large v3", about: "More accurate, best with a graphics card", runsWith: "faster-whisper", files: [["config.json", 2394], ["model.bin", 3087284237], ["preprocessor_config.json", 340], ["tokenizer.json", 2480617], ["vocabulary.json", 1068114]] },
    ],
  },
  {
    id: "faces", label: "Faces", picks: [
      { repo: "opencv/face_detection_yunet", name: "yunet", title: "YuNet", about: "Finds the faces in a picture", runsWith: "OpenCV", files: [["face_detection_yunet_2023mar.onnx", 232589]] },
      { repo: "fal/AuraFace-v1", name: "auraface", title: "AuraFace", about: "Tells whether two faces are the same person", runsWith: "ONNX Runtime", files: [["glintr100.onnx", 260694151]] },
    ],
  },
  {
    id: "images", label: "Images", picks: [
      { repo: "PekingU/rtdetr_r50vd", name: "rt-detr", title: "RT-DETR", about: "Finds everyday objects in a picture", runsWith: "Transformers", files: [["config.json", 5113], ["model.safetensors", 172175856], ["preprocessor_config.json", 841]] },
      { repo: "google/siglip2-base-patch16-224", name: "siglip2", title: "SigLIP 2", about: "Searches and sorts pictures by what they show", runsWith: "Transformers", files: [["config.json", 253], ["model.safetensors", 1500800904], ["preprocessor_config.json", 394], ["special_tokens_map.json", 636], ["tokenizer.json", 34363039], ["tokenizer.model", 4241003], ["tokenizer_config.json", 47164]] },
    ],
  },
]
