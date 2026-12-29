package scan

var categories = map[string][]string{
	"video":      {".mp4", ".mkv", ".mov", ".avi", ".wmv", ".webm", ".m4v", ".mpg", ".mpeg", ".flv", ".ts", ".m2ts"},
	"audio":      {".mp3", ".flac", ".wav", ".aac", ".ogg", ".m4a", ".wma", ".aiff", ".opus"},
	"image":      {".jpg", ".jpeg", ".png", ".gif", ".bmp", ".tif", ".tiff", ".heic", ".webp", ".raw", ".cr2", ".cr3", ".nef", ".arw", ".dng", ".psd", ".svg"},
	"archive":    {".zip", ".7z", ".rar", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".zst", ".lz4", ".cab"},
	"disk image": {".iso", ".img", ".dmg", ".vhd", ".vhdx", ".vmdk", ".qcow2", ".vdi", ".wim", ".esd", ".hdd", ".hda", ".chd"},
	"installer":  {".msi", ".exe", ".pkg", ".deb", ".rpm", ".appimage", ".msix", ".apk", ".ipa"},
	"document":   {".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".odt", ".ods", ".txt", ".md", ".rtf", ".epub"},
	"code":       {".go", ".js", ".ts", ".py", ".rs", ".java", ".c", ".cpp", ".h", ".cs", ".rb", ".php", ".swift", ".kt", ".json", ".yaml", ".yml", ".xml", ".html", ".css"},
	"binary":     {".dll", ".so", ".dylib", ".a", ".lib", ".o", ".obj", ".pdb", ".jar", ".class", ".wasm", ".node", ".pyc"},
	"database":   {".db", ".sqlite", ".sqlite3", ".mdb", ".accdb", ".ldb", ".mdf", ".ndf", ".pst", ".ost"},
	"log":        {".log", ".etl", ".evtx", ".trace", ".dmp", ".hprof"},
	"model":      {".gguf", ".safetensors", ".ckpt", ".pt", ".pth", ".onnx", ".h5"}, // not .bin: weights, disc images, ROMs and data all use it
	"temporary":  {".tmp", ".temp", ".bak", ".old", ".swp", ".part", ".crdownload"},
}

var extCategory = func() map[string]string {
	m := map[string]string{}
	for cat, exts := range categories {
		for _, e := range exts {
			m[e] = cat
		}
	}
	return m
}()

// Category returns a coarse category for a lower-case extension such as ".mp4".
func Category(ext string) string {
	if c, ok := extCategory[ext]; ok {
		return c
	}
	return "other"
}
