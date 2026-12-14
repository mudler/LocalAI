package application

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/core/services/studio/media"
)

// chooseHelperModel returns the model a media tool uses: the one the setting
// names when it is installed, otherwise the first installed model, by name,
// that has the capability and is loaded now, otherwise the first by name. A
// loaded model answers at once; another may take minutes to start. A nil
// loaded set keeps the order by name. It returns "" when there is none.
func chooseHelperModel(setting string, all []config.ModelConfig, flag config.ModelConfigUsecase, loaded map[string]bool) string {
	if setting != "" {
		for _, m := range all {
			if m.Name == setting {
				return setting
			}
		}
	}
	var names []string
	for i := range all {
		if all[i].HasUsecases(flag) {
			names = append(names, all[i].Name)
		}
	}
	return localaitools.FirstPreferLoaded(names, loaded)
}

// chooseVisionModel returns the model describe_image uses in a chat whose own
// model is chatModel: the one the setting names when it is installed, then the
// chat's own model when it can look at images, then the first installed model
// that can and is loaded now, then the first that can by name. The chat's model
// comes before any other model because the person chose it, and it may be the
// only one they may use. A nil loaded set keeps the order by name.
//
// Last, the chat's own model is a guess (guess is true) when it is a
// passthrough cloud-proxy model with no vision declaration: LocalAI cannot
// ask the upstream what it accepts, and it may take images. A local model
// without vision is not tried, since an image would fail or be ignored.
// It returns "" when no model can be tried.
func chooseVisionModel(setting, chatModel string, all []config.ModelConfig, loaded map[string]bool) (model string, guess bool) {
	if setting != "" {
		for _, m := range all {
			if m.Name == setting {
				return setting, false
			}
		}
	}
	// VisionSupported as well as the flag: a declared flag does not make an
	// image reach a cloud model in translate mode.
	var names []string
	for i := range all {
		if !all[i].HasUsecases(config.FLAG_VISION) || !all[i].VisionSupported() {
			continue
		}
		if all[i].Name == chatModel {
			return chatModel, false
		}
		names = append(names, all[i].Name)
	}
	if len(names) > 0 {
		return localaitools.FirstPreferLoaded(names, loaded), false
	}
	for i := range all {
		if chatModel != "" && all[i].Name == chatModel && all[i].IsCloudProxyBackendPassthrough() {
			return chatModel, true
		}
	}
	return "", false
}

// studioVisionModel is describe_image's chooser, read when the tool runs, so
// a change of the setting or of a model applies at once.
// studioMediaClient gives describe_image and transcribe_audio the in-process
// client of the assistant. It is looked up at each call: the client is built
// after the chats service.
func (a *Application) studioMediaClient() media.Client {
	if a.assistantClient == nil {
		return nil
	}
	return a.assistantClient
}

func (a *Application) studioVisionModel(chatModel string) (string, bool) {
	return chooseVisionModel(a.applicationConfig.ChatsVisionModel, chatModel, a.ModelConfigLoader().GetAllModelsConfigs(), a.loadedModelSet())
}

// loadedModelSet is the set of models resident now. The loader's store covers
// this process and, in distributed mode, the models the node registry holds as
// loaded. When it cannot be read the set is empty and the choosers keep their
// order by name.
func (a *Application) loadedModelSet() map[string]bool {
	out := map[string]bool{}
	ml := a.ModelLoader()
	if ml == nil {
		return out
	}
	for _, m := range ml.ListLoadedModels() {
		out[m.ID] = true
	}
	return out
}

// studioHelperModel is the media tools' resolver: the instance settings, read
// when a tool runs, so a change applies at once.
func (a *Application) studioHelperModel(c media.Capability) string {
	cfg := a.applicationConfig
	all := a.ModelConfigLoader().GetAllModelsConfigs()
	if c == media.Vision {
		return chooseHelperModel(cfg.ChatsVisionModel, all, config.FLAG_VISION, a.loadedModelSet())
	}
	return chooseHelperModel(cfg.ChatsTranscriptionModel, all, config.FLAG_TRANSCRIPT, a.loadedModelSet())
}
