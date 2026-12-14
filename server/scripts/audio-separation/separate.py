"""Run UVR MDX-Net on a 44.1 kHz stereo PCM WAV and write one separated stem."""

import argparse
import wave

import numpy as np
from numpy.lib.stride_tricks import sliding_window_view
import onnxruntime as ort


def separate(model, input_path, output_path, stem):
    options = ort.SessionOptions()
    options.intra_op_num_threads = 2
    options.inter_op_num_threads = 1
    session = ort.InferenceSession(model, sess_options=options, providers=["CPUExecutionProvider"])
    meta = session.get_modelmeta().custom_metadata_map
    if meta.get("model_type") != "UVR" or meta.get("window_type") != "hann":
        raise ValueError("Expected a UVR MDX-Net model with a Hann window")
    sample_rate = int(meta["sample_rate"])
    fft_size = int(meta["n_fft"])
    hop = int(meta["hop_length"])
    frequency_bins = int(meta["dim_f"])
    time_bins = int(meta["dim_t"])
    margin = fft_size // 2
    chunk_size = (time_bins - 1) * hop
    usable = chunk_size - 2 * margin
    overlap = min(sample_rate // 4, usable // 4)
    advance = usable - overlap
    fade = np.linspace(0, 1, overlap, dtype=np.float32)
    window = np.hanning(fft_size + 1)[:-1].astype(np.float32)
    window_power = window * window
    input_name = session.get_inputs()[0].name

    def predict(chunk):
        padded = np.pad(chunk, ((0, 0), (margin, margin)), mode="reflect")
        windows = sliding_window_view(padded, fft_size, axis=1)[:, ::hop]
        spectrum = np.fft.rfft(windows * window, axis=-1)[..., :frequency_bins]
        # MDX-Net input order is left real, left imaginary, right real, right imaginary.
        values = np.stack((spectrum.real, spectrum.imag), axis=1)
        values = values.reshape(1, 4, time_bins, frequency_bins).transpose(0, 1, 3, 2)
        features = np.ascontiguousarray(values, dtype=np.float32)
        # Suppress the DC and lowest bins, matching UVR's MDX preprocessing.
        features[:, :, :3] = 0
        predicted = session.run(None, {input_name: features})[0][0]
        components = predicted[::2] + 1j * predicted[1::2]
        frames = np.fft.irfft(components.transpose(0, 2, 1), n=fft_size, axis=-1) * window
        signal = np.zeros_like(padded)
        gain = np.zeros(signal.shape[1], dtype=np.float32)
        for index, frame in enumerate(frames.transpose(1, 0, 2)):
            start = index * hop
            end = start + fft_size
            signal[:, start:end] += frame
            gain[start:end] += window_power
        valid = slice(margin, margin + chunk_size)
        return signal[:, valid] / gain[valid]

    with wave.open(input_path, "rb") as source, wave.open(output_path, "wb") as output:
        if (source.getnchannels(), source.getsampwidth(), source.getframerate()) != (2, 2, sample_rate):
            raise ValueError(f"Expected 16-bit stereo WAV at {sample_rate} Hz")
        total = source.getnframes()
        if not total:
            raise ValueError("No audio samples")
        output.setparams(source.getparams())
        previous = None
        for start in range(0, total, advance):
            first = max(0, start - margin)
            last = min(total, start + usable + margin)
            source.setpos(first)
            samples = np.frombuffer(source.readframes(last - first), dtype="<i2").reshape(-1, 2).T
            chunk = np.zeros((2, chunk_size), dtype=np.float32)
            offset = first - start + margin
            chunk[:, offset : offset + samples.shape[1]] = samples / 32768.0
            count = min(usable, total - start)
            middle = slice(margin, margin + count)
            estimate = predict(chunk)[:, middle]
            if stem == "background":
                estimate = chunk[:, middle] - estimate
            if previous is not None:
                blend = min(count, overlap)
                estimate[:, :blend] = (
                    previous[:, :blend] * (1 - fade[:blend]) + estimate[:, :blend] * fade[:blend]
                )
            done = start + count >= total
            written = count if done else advance
            pcm = np.clip(np.rint(estimate[:, :written].T * 32768), -32768, 32767).astype("<i2")
            output.writeframesraw(pcm.tobytes())
            if done:
                break
            previous = estimate[:, advance:].copy()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("model")
    parser.add_argument("input")
    parser.add_argument("output")
    parser.add_argument("stem", choices=("vocal", "background"))
    args = parser.parse_args()
    separate(args.model, args.input, args.output, args.stem)
