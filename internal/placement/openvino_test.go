package placement

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlacement_OpenVINOOutputGuard(t *testing.T) {
	const fixture = `
import sys
from types import SimpleNamespace as NS
cfg = NS()
def generate(prompt, images, config, guard):
    assert prompt == "formatted" and config.apply_chat_template is False
    assert guard.write(42) == "run"
    assert guard.write([22, 0]) == "cancel"
    return NS(texts=["partial answer"])
tokenizer = NS(apply_chat_template=lambda h, add: "formatted", encode=lambda *a, **kw: NS(input_ids=NS(size=25)))
pipe = NS(get_generation_config=lambda: cfg, get_tokenizer=lambda: tokenizer, generate=generate)
sys.modules["openvino_genai"] = NS(VLMPipeline=lambda *args: pipe, StreamerBase=object,
    StreamingStatus=NS(CANCEL="cancel", RUNNING="run"))
sys.argv = ["worker","/model","test","1234","131072"]
__name__ = "test"
`
	const checks = `
left, right = socket.socketpair()
with left:
    guard = Guard(None, left)
    assert guard.write(42) == "run"
    right.close()
    assert guard.write(42) == "cancel" and guard.canceled
assert Chat.timeout == 30
def blocked(ids):
    raise TimeoutError()
guard = Guard(None)
guard.text = NS(write=blocked)
assert guard.write(42) == "cancel" and guard.canceled
guard.end()
messages = [dict(role="user", content="test")]
try:
    complete(messages, 128)
except RuntimeError as e:
    assert "Invalid OpenVINO output" in str(e)
else:
    raise AssertionError("Accepted padding after partial text")
try:
    complete(messages, 131072)
except ValueError as e:
    assert "exceed context" in str(e)
else:
    raise AssertionError("Ignored input token count")
`
	out, err := exec.CommandContext(t.Context(), "python3", "-c", fixture+openvinoWorker+checks).CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestPlacement_OpenVINOAdmission(t *testing.T) {
	const checks = `
import tempfile
from types import SimpleNamespace as NS
cpu = NS(get_property=lambda *args: "Intel CPU")
sys.modules["openvino"] = NS(__version__="2026.5.1-build",Core=lambda:cpu)
sys.modules["openvino_genai"] = NS(__version__="2026.5.1.0")
sys.modules["openvino_tokenizers"] = NS(__version__="2026.5.1.0")
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    req = dict(name="test",port=5800,model=dict(engine="openvino",context=131072,path=str(root/"openvino_language_model.xml")))
    for part in ("language_model","text_embeddings_model","text_embeddings_per_layer_model",
                 "vision_embeddings_model","tokenizer","detokenizer"):
        for ext in ("xml","bin"):
            (root/f"openvino_{part}.{ext}").touch()
    text = dict(model_type="gemma4_text",pad_token_id=0,num_kv_shared_layers=20,num_hidden_layers=35,
                num_key_value_heads=1,global_head_dim=512,max_position_embeddings=131072)
    (root/"config.json").write_text(json.dumps(dict(text_config=text)))
    export = dict(dtype="int4",quantization_config=dict(processor="google/gemma-4-E2B-it-qat-q4_0-unquantized"))
    (root/"openvino_config.json").write_text(json.dumps(export))
    available_ram_mib = lambda: 1024
    assert propose(req) == {}
    available_ram_mib = lambda: 24576
    plan = propose(req)
    assert plan["needs"] == {} and plan["memoryMiB"] == 13824
    assert plan["argv"][1:] == [tmp,"test","5800","131072"]
    sys.modules["openvino_tokenizers"].__version__="2026.2.0.0"
    try:
        propose(req)
    except ValueError as err:
        assert "matched" in str(err)
    else:
        raise AssertionError("Mismatched tokenizer accepted")
`
	out, err := exec.CommandContext(t.Context(), "python3", "-c", "__name__='test'\n"+adapter+checks).CombinedOutput()
	require.NoError(t, err, string(out))
}
